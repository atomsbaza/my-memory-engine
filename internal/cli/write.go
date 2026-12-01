// Write-side subcommands: add, touch, cite, review, supersede. All guards,
// dedup bands, quarantine rules and commit-failure reporting live in
// internal/domain; these handlers only parse the Python flag surface and print
// its result contract.
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

// cmdAdd writes one record (Python cmd_add).
func cmdAdd(e *Env, c command, argv []string) int {
	fs := e.flagSet(c)
	layer := fs.String("layer", "", "layer ของ record (เช่น lesson)")
	scope := fs.String("scope", "", "global | project:<Name> | repo:<owner/name> | agent:<name>")
	file := fs.String("file", "", "path ของเนื้อหา หรือ - สำหรับ stdin")
	title := fs.String("title", "", "title (default: บรรทัดแรกของเนื้อหา)")
	var tags stringsFlag
	fs.Var(&tags, "tag", "tag (ซ้ำได้)")
	confidence := fs.String("confidence", "0.9", "confidence 0..1")
	decay := fs.String("decay", "1.0", "decay 0..1")
	halfLife := fs.String("half-life", "", "half life (วัน)")
	source := fs.String("source", "agent:unknown", "source (agent:<name> | import:... | external:...)")
	session := fs.String("session", "", "session id")
	var evidence stringsFlag
	fs.Var(&evidence, "evidence", "หลักฐาน/ที่มา (ซ้ำได้)")
	supersedes := fs.String("supersedes", "", "id ของ record เดิมที่ถูกแทนที่")
	supersede := fs.Bool("supersede", false, "แทนที่ record ที่ซ้ำโดยอัตโนมัติ")
	id := fs.String("id", "", "id ที่ต้องการ (default: คำนวณจากเนื้อหา)")
	created := fs.String("created", "", "วันที่สร้าง (ISO)")
	expires := fs.String("expires", "none", "none | YYYY-MM-DD | +21d | +2w | +3m")
	sensitivity := fs.String("sensitivity", "internal", "public | internal | private")
	force := fs.Bool("force", false, "ข้าม dedup/id ซ้ำ (ของเดิมไม่ถูกเขียนทับ — ใช้ supersede)")
	problem := fs.String("problem", "", "root-cause/grouping key ของ record (≤80 ตัวอักษร เช่น rate-limit-retry)")
	predicted := fs.String("predicted", "", "สิ่งที่ record นี้คาดว่าจะแก้/ดีขึ้น — บันทึกตอนเขียน ก่อน verify (≤200)")
	observed := fs.String("observed", "", "ผลที่วัดได้จริง (ปกติใช้ mem outcome ภายหลัง ไม่ใช่ตอน add)")
	model := fs.String("model", "", "policy model/harness ที่ validate (≤40 เช่น claude, gemini, omp)")
	validFrom := fs.String("valid-from", "", "วันที่เริ่มมีผล (YYYY-MM-DD)")
	validTo := fs.String("valid-to", "", "วันที่สิ้นสุดผล (YYYY-MM-DD)")
	var contradicts stringsFlag
	fs.Var(&contradicts, "contradicts", "id ของ record ที่ขัดแย้ง (ซ้ำได้)")
	autoLink := fs.Bool("auto-link", false, "เชื่อม related edges อัตโนมัติด้วย Jaccard 0.40–0.87 (Zero-LLM)")
	noCommit := fs.Bool("no-commit", false, "เขียนไฟล์แต่ไม่ commit")
	if _, code, stop := e.parseArgs(c, fs, argv); stop {
		return code
	}
	if *layer == "" {
		return e.usagef("ต้องระบุ --layer")
	}
	if *scope == "" {
		return e.usagef("ต้องระบุ --scope")
	}
	if *file == "" {
		return e.usagef("ต้องระบุ --file (ใช้ - สำหรับ stdin)")
	}

	body, err := e.readBody(*file)
	if err != nil {
		return e.fail(err)
	}

	root, err := e.root()
	if err != nil {
		return e.fail(err)
	}
	res, err := domain.Add(root, store.Record{Layer: *layer, Scope: *scope, Body: body}, domain.AddOptions{
		ID:          *id,
		Title:       *title,
		Tags:        tags,
		Confidence:  *confidence,
		Decay:       *decay,
		HalfLife:    *halfLife,
		Source:      *source,
		Session:     *session,
		Evidence:    evidence,
		Supersedes:  *supersedes,
		Supersede:   *supersede,
		Created:     *created,
		Expires:     *expires,
		Sensitivity: *sensitivity,
		Force:       *force,
		Problem:     *problem,
		Predicted:   *predicted,
		Observed:    *observed,
		Model:       *model,
		ValidFrom:   *validFrom,
		ValidTo:     *validTo,
		Contradicts: contradicts,
		AutoLink:    *autoLink,
		NoCommit:    *noCommit,
	})
	if err != nil {
		return e.fail(err)
	}
	if res.Idempotent {
		// content_sha256 twin already on disk: nothing was written.
		fmt.Fprintln(e.Stdout, res.Message)
		return ExitOK
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(e.Stderr, "mem: %s\n", w)
	}
	if !res.Committed && res.CommitReason != "" {
		// The record is on disk; the commit failed. Observable, non-fatal
		// (REQ-STORE-03) — `mem sync` will pick the file up later.
		fmt.Fprintf(e.Stderr, "mem: git commit ล้มเหลว: %s\n", firstLine(res.CommitReason))
	}
	fmt.Fprintf(e.Stdout, "%s\t%s", res.ID, res.Rel)
	if res.Superseded != "" {
		fmt.Fprintf(e.Stdout, "\tsuperseded=%s", res.Superseded)
	}
	if len(res.Related) > 0 {
		fmt.Fprintf(e.Stdout, "\trelated=%s", strings.Join(res.Related, ","))
	}
	fmt.Fprintln(e.Stdout)
	return ExitOK
}

// readBody reads the --file payload ("-" = stdin) and trims it like Python.
func (e *Env) readBody(path string) (string, error) {
	var data []byte
	var err error
	if path == "-" {
		if e.Stdin == nil {
			return "", fmt.Errorf("เนื้อหาว่าง — ส่งทาง stdin ด้วย --file -")
		}
		data, err = io.ReadAll(e.Stdin)
	} else {
		data, err = os.ReadFile(expandUser(path))
	}
	if err != nil {
		return "", fmt.Errorf("อ่าน %s: %w", path, err)
	}
	body := strings.TrimSpace(string(data))
	if body == "" {
		return "", fmt.Errorf("เนื้อหาว่าง — ส่งทาง stdin ด้วย --file -")
	}
	return body, nil
}

// cmdTouch bumps last_used (Python cmd_touch).
func cmdTouch(e *Env, c command, argv []string) int {
	fs := e.flagSet(c)
	args, code, stop := e.parseArgs(c, fs, argv)
	if stop {
		return code
	}
	if code, stop := e.needArgs(len(args), 1, "<id>"); stop {
		return code
	}
	root, err := e.root()
	if err != nil {
		return e.fail(err)
	}
	recs, err := e.scan(root)
	if err != nil {
		return e.fail(err)
	}
	id := args[0]
	for _, r := range recs {
		if r.ID != id && !strings.HasPrefix(r.ID, id) {
			continue
		}
		if lastOf(r) == today() {
			fmt.Fprintf(e.Stdout, "%s แตะแล้ววันนี้\n", r.ID)
			return ExitOK
		}
		if _, terr := domain.Touch(root, []store.Record{r}); terr != nil {
			return e.fail(terr)
		}
		fmt.Fprintf(e.Stdout, "touched %s\n", r.ID)
		return ExitOK
	}
	fmt.Fprintf(e.Stderr, "mem: ไม่พบ record: %s\n", id)
	return ExitError
}

// cmdCite records one real use (uses + 1) under the store lock.
func cmdCite(e *Env, c command, argv []string) int {
	fs := e.flagSet(c)
	args, code, stop := e.parseArgs(c, fs, argv)
	if stop {
		return code
	}
	if code, stop := e.needArgs(len(args), 1, "<id>"); stop {
		return code
	}
	root, err := e.root()
	if err != nil {
		return e.fail(err)
	}
	full, err := domain.Cite(root, args[0])
	if err != nil {
		return e.fail(err)
	}
	row := map[string]any{"t": nowStamp(), "type": "cite", "id": full, "agent": agentEnv(), "session": "-"}
	if lerr := logEvent(root, row); lerr != nil {
		fmt.Fprintf(e.Stderr, "mem: %v\n", lerr)
	}
	fmt.Fprintln(e.Stdout, full)
	return ExitOK
}

// cmdOutcome records the measured outcome of one record (v0.3 SIM batch):
// observed = "fixed: …; missed: …; note: …", last_used bumped, uses NOT
// touched (citing and measuring are different signals). Exit contract: 0
// written, 1 id not found / too-long summary, 2 usage (no outcome part).
func cmdOutcome(e *Env, c command, argv []string) int {
	fs := e.flagSet(c)
	fixed := fs.String("fixed", "", "อะไรที่ดีขึ้น/ผ่านหลังใช้ record นี้")
	missed := fs.String("missed", "", "อะไรที่ยังพลาด/ไม่ดีขึ้น")
	note := fs.String("note", "", "หมายเหตุการวัด (เช่น model, benchmark, round)")
	args, code, stop := e.parseArgs(c, fs, argv)
	if stop {
		return code
	}
	if code, stop := e.needArgs(len(args), 1, "<id>"); stop {
		return code
	}
	root, err := e.root()
	if err != nil {
		return e.fail(err)
	}
	full, observed, err := domain.Outcome(root, args[0], *fixed, *missed, *note)
	if err != nil {
		return e.fail(err)
	}
	row := map[string]any{"t": nowStamp(), "type": "outcome", "id": full, "agent": agentEnv(), "session": "-"}
	if lerr := logEvent(root, row); lerr != nil {
		fmt.Fprintf(e.Stderr, "mem: %v\n", lerr)
	}
	fmt.Fprintf(e.Stdout, "%s\t%s\n", full, observed)
	return ExitOK
}

// cmdReview is two verbs behind one name: the quarantine exit (the only way
// sensitivity un-quarantines — it requires screening evidence and it writes)
// and, with --stale, the read-only staleness report of decay candidates.
func cmdReview(e *Env, c command, argv []string) int {
	fs := e.flagSet(c)
	var evidence stringsFlag
	fs.Var(&evidence, "evidence", `เช่น "reviewed: อ่านแล้ว ปลอดภัย"`)
	stale := fs.Bool("stale", false, "รายงาน record active ที่ไม่ถูกใช้ ≥ N วัน (read-only)")
	days := fs.Int("days", domain.DefaultStaleDays, "threshold ของ --stale (default 90)")
	asJSON := fs.Bool("json", false, "พิมพ์ --stale เป็น JSON array")
	limit := fs.Int("limit", 0, "แถวสูงสุดของ --stale (0 = ทั้งหมด)")
	args, code, stop := e.parseArgs(c, fs, argv)
	if stop {
		return code
	}
	if *days < 0 {
		return e.usagef("--days ต้อง >= 0")
	}
	if *limit < 0 {
		return e.usagef("--limit ต้อง >= 0")
	}
	if *stale {
		if len(args) != 0 {
			return e.usagef("review --stale ไม่รับ <id>: %s", args[0])
		}
		return cmdReviewStale(e, *days, *limit, *asJSON)
	}
	if code, stop := e.needArgs(len(args), 1, "<id>"); stop {
		return code
	}
	if len(evidence) == 0 {
		return e.usagef(`review ต้องมี --evidence "reviewed: <หมายเหตุ>"`)
	}
	root, err := e.root()
	if err != nil {
		return e.fail(err)
	}
	id := args[0]
	// Resolve the exact id first so the report names the full id (Python r.id).
	full := id
	recs, serr := e.scan(root)
	if serr != nil {
		return e.fail(serr)
	}
	var matches []store.Record
	for _, r := range recs {
		if strings.HasPrefix(r.ID, id) {
			matches = append(matches, r)
		}
	}
	if len(matches) == 1 {
		full = matches[0].ID
	}
	if err := domain.Review(root, id, evidence); err != nil {
		return e.fail(err)
	}
	row := map[string]any{"t": nowStamp(), "type": "review", "id": full, "agent": agentEnv(), "session": "-"}
	if lerr := logEvent(root, row); lerr != nil {
		fmt.Fprintf(e.Stderr, "mem: %v\n", lerr)
	}
	fmt.Fprintf(e.Stdout, "%s\treviewed\n", full)
	return ExitOK
}

// cmdSupersede marks <old> superseded by <new> (Python cmd_supersede).
func cmdSupersede(e *Env, c command, argv []string) int {
	fs := e.flagSet(c)
	with := fs.String("with", "", "id ของ record ใหม่")
	fs.Bool("no-commit", false, "ยอมรับเพื่อ compatibility (supersede ไม่ commit เอง — `mem sync`/stop hook เก็บให้)")
	args, code, stop := e.parseArgs(c, fs, argv)
	if stop {
		return code
	}
	if code, stop := e.needArgs(len(args), 1, "<old> --with <new>"); stop {
		return code
	}
	if *with == "" {
		return e.usagef("ต้องระบุ --with <new>")
	}
	root, err := e.root()
	if err != nil {
		return e.fail(err)
	}
	old := args[0]
	if err := domain.Supersede(root, old, *with); err != nil {
		return e.fail(err)
	}
	fmt.Fprintf(e.Stdout, "%s -> superseded by %s\n", old, *with)
	return ExitOK
}

// cmdReviewStale prints the staleness report: a header with the total and the
// threshold, then one row per record, days-desc. Read-only, exit 0 even when
// the list is empty; exit 2 only on usage errors (validated by the caller).
func cmdReviewStale(e *Env, days, limit int, asJSON bool) int {
	root, err := e.root()
	if err != nil {
		return e.fail(err)
	}
	entries, err := domain.StaleReport(root, days)
	if err != nil {
		return e.fail(err)
	}
	rows := entries
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	if asJSON {
		enc := json.NewEncoder(e.Stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(rows); err != nil {
			return e.fail(err)
		}
		return ExitOK
	}
	fmt.Fprintf(e.Stdout, "stale: %d record(s) ไม่ถูกใช้ ≥ %d วัน (last_used หรือ created)\n",
		len(entries), days)
	if len(rows) == 0 {
		fmt.Fprintln(e.Stdout, "  (none)")
	}
	for _, en := range rows {
		fmt.Fprintf(e.Stdout, "%s  %s/%s  days=%d  decay=%.2f  %s  %s\n",
			en.ID, en.Layer, en.Scope, en.Days, en.Decay, en.Title, en.File)
	}
	return ExitOK
}
