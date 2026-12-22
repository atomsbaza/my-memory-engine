// P2.1 lifecycle tests: supersede chains, cite counters, the review-only
// quarantine escape, and touch. Synthetic fixtures only.
package domain

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/store"
)

func TestSupersedeChain(t *testing.T) {
	root := copyHome(t)
	l1 := mustAdd(t, root, []string{"chain", "first", "generation"}, AddOptions{Title: "chain first"})
	l2 := mustAdd(t, root, []string{"chain", "second", "generation"}, AddOptions{Title: "chain second"})
	l3 := mustAdd(t, root, []string{"chain", "third", "generation"}, AddOptions{Title: "chain third"})

	if err := Supersede(root, l1.ID, l2.ID); err != nil {
		t.Fatalf("supersede l1 -> l2: %v", err)
	}
	if err := Supersede(root, l2.ID, l3.ID); err != nil {
		t.Fatalf("supersede l2 -> l3: %v", err)
	}

	got1 := recByID(t, root, l1.ID)
	got2 := recByID(t, root, l2.ID)
	got3 := recByID(t, root, l3.ID)
	if got1.Status != "superseded" || got2.Status != "superseded" {
		t.Fatalf("statuses = %q/%q, want superseded/superseded", got1.Status, got2.Status)
	}
	if got3.Status != "active" {
		t.Fatalf("newest status = %q, want active", got3.Status)
	}
	if s := strField(got2.Front, "supersedes"); s != l1.ID {
		t.Fatalf("l2 supersedes = %q, want %q", s, l1.ID)
	}
	if s := strField(got3.Front, "supersedes"); s != l2.ID {
		t.Fatalf("l3 supersedes = %q, want %q", s, l2.ID)
	}

	if err := Supersede(root, "lesson.deadbeef", l3.ID); err == nil ||
		!strings.Contains(err.Error(), "ไม่พบ old record") {
		t.Fatalf("missing old must fail loudly, got %v", err)
	}
	if err := Supersede(root, l1.ID, "lesson.deadbeef"); err == nil ||
		!strings.Contains(err.Error(), "ไม่พบ new record") {
		t.Fatalf("missing new must fail loudly, got %v", err)
	}
}

func TestCiteIncrementsUses(t *testing.T) {
	root := copyHome(t)
	id := "lesson.bbbb0001"

	full, err := Cite(root, id)
	if err != nil {
		t.Fatalf("cite: %v", err)
	}
	if full != "lesson.bbbb0001" {
		t.Fatalf("cite returned %q, want the full id", full)
	}
	rec := recByID(t, root, full)
	if rec.Uses != 1 {
		t.Fatalf("uses = %d, want 1", rec.Uses)
	}
	if got := strField(rec.Front, "last_used"); got != today() {
		t.Fatalf("last_used = %q, want today %q", got, today())
	}

	if _, err := Cite(root, full); err != nil {
		t.Fatalf("second cite: %v", err)
	}
	if rec := recByID(t, root, full); rec.Uses != 2 {
		t.Fatalf("uses after second cite = %d, want 2", rec.Uses)
	}

	// Ambiguous prefix and unknown id are loud failures.
	if _, err := Cite(root, "bbbb"); err == nil || !strings.Contains(err.Error(), "id ไม่ชัด") {
		t.Fatalf("ambiguous prefix must fail, got %v", err)
	}
	if _, err := Cite(root, "ffff0001"); err == nil || !strings.Contains(err.Error(), "ตรง 0") {
		t.Fatalf("unknown id must fail, got %v", err)
	}
}

func TestReviewOnlyQuarantineEscape(t *testing.T) {
	root := copyHome(t)
	gitInit(t, root)
	const qid = "lesson.bbbb0004"

	// Quarantine exclusion: the record never surfaces in selection while
	// quarantined, even for a query naming its content.
	recs := nil2Records(t, root)
	sel := Select(recs, "external content quarantine screened", "", []string{"lesson"}, 10)
	for _, r := range sel {
		if r.ID == qid {
			t.Fatal("quarantined record leaked into selection")
		}
	}

	// Review requires evidence.
	if err := Review(root, qid, nil); err == nil || !strings.Contains(err.Error(), "review ต้องมี --evidence") {
		t.Fatalf("review without evidence must fail, got %v", err)
	}
	// Non-quarantine records cannot be reviewed.
	if err := Review(root, "lesson.bbbb0001", []string{"reviewed: x"}); err == nil ||
		!strings.Contains(err.Error(), "ไม่ได้อยู่ใน quarantine") {
		t.Fatalf("review of non-quarantine must fail, got %v", err)
	}

	if err := Review(root, qid, []string{"reviewed: fixture-screen passed"}); err != nil {
		t.Fatalf("review: %v", err)
	}
	rec := recByID(t, root, qid)
	if rec.Sensitivity != "internal" {
		t.Fatalf("sensitivity = %q, want internal", rec.Sensitivity)
	}
	ev := evidenceStrings(rec.Front)
	if len(ev) != 1 || ev[0] != "reviewed: fixture-screen passed" {
		t.Fatalf("evidence = %v, want the screening note attached", ev)
	}

	// Control: after review the record is selectable.
	sel2 := Select(nil2Records(t, root), "external content quarantine screened", "", []string{"lesson"}, 10)
	found := false
	for _, r := range sel2 {
		if r.ID == qid {
			found = true
		}
	}
	if !found {
		t.Fatal("reviewed record must surface in selection")
	}

	// The review commit is durable: the unquarantine commit exists.
	out, err := execCommand(root, "log", "--oneline")
	if err != nil {
		t.Fatalf("git log: %v", err)
	}
	if !strings.Contains(out, "unquarantine "+qid) {
		t.Fatalf("want unquarantine commit, log:\n%s", out)
	}
}

func TestReviewCommitFailureStillPersists(t *testing.T) {
	root := copyHome(t) // no git repo → commit fails after the rewrite
	const qid = "lesson.bbbb0004"
	err := Review(root, qid, []string{"reviewed: fixture-screen"})
	if err == nil || !strings.Contains(err.Error(), "commit failed") {
		t.Fatalf("non-repo review must report the commit failure, got %v", err)
	}
	// The unquarantine itself persisted — the failure is observable, not lost.
	rec := recByID(t, root, qid)
	if rec.Sensitivity != "internal" {
		t.Fatalf("sensitivity = %q, want internal despite commit failure", rec.Sensitivity)
	}
}

func TestTouchBumpsLastUsed(t *testing.T) {
	root := copyHome(t)
	rec := recByID(t, root, "lesson.bbbb0001")

	n, err := Touch(root, []store.Record{rec})
	if err != nil {
		t.Fatalf("touch: %v", err)
	}
	if n != 1 {
		t.Fatalf("touched %d, want 1", n)
	}
	if got := strField(recByID(t, root, rec.ID).Front, "last_used"); got != today() {
		t.Fatalf("last_used = %q, want %q", got, today())
	}
	// Touching an already-today record is a no-op.
	n, err = Touch(root, []store.Record{recByID(t, root, rec.ID)})
	if err != nil || n != 0 {
		t.Fatalf("second touch: n=%d err=%v, want 0/nil", n, err)
	}
}

func TestReindexAfterMutation(t *testing.T) {
	root := copyHome(t)
	res := mustAdd(t, root, []string{"index", "refresh", "after", "write"}, AddOptions{Title: "index refresh lesson"})

	// Add rebuilds the derived index: the new record is searchable and the
	// index count matches the tree.
	ix, err := openIndex(root)
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	ids, serr := ix.Search("index refresh", 10)
	if serr != nil {
		t.Fatal(serr)
	}
	found := false
	for _, id := range ids {
		if id == res.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("new record %s missing from derived index (ids=%v)", res.ID, ids)
	}
	n, cerr := ix.Count()
	if cerr != nil {
		t.Fatal(cerr)
	}
	recs, _ := store.ScanWithReport(root)
	if n != len(recs.Records) {
		t.Fatalf("index count = %d, want %d", n, len(recs.Records))
	}
	if _, err := os.Stat(filepath.Join(root, ".memory")); err != nil {
		t.Fatalf("index directory must exist: %v", err)
	}
}

// --- Outcome (v0.3 SIM measured-outcome verb) -------------------------------

func TestOutcomeWritesObservedNotUses(t *testing.T) {
	root := copyHome(t)
	gitInit(t, root)
	id := "lesson.bbbb0001"

	full, observed, err := Outcome(root, id, "failed เหลือ 4%", "p99 ยังช้า", "วัดบน omp")
	if err != nil {
		t.Fatalf("outcome: %v", err)
	}
	if full != id {
		t.Fatalf("outcome returned %q, want %q", full, id)
	}
	want := "fixed: failed เหลือ 4%; missed: p99 ยังช้า; note: วัดบน omp"
	if observed != want {
		t.Fatalf("observed = %q, want %q", observed, want)
	}
	rec := recByID(t, root, id)
	if got := strField(rec.Front, "observed"); got != want {
		t.Fatalf("observed front-matter = %q, want %q", got, want)
	}
	if got := strField(rec.Front, "last_used"); got != today() {
		t.Fatalf("last_used = %q, want today %q", got, today())
	}
	if rec.Uses != 0 {
		t.Fatalf("uses = %d, want 0 — outcome must not bump uses (cite owns that)", rec.Uses)
	}

	// A second outcome replaces the summary with the latest measurement and
	// still leaves uses alone.
	if _, _, err := Outcome(root, id, "", "", "re-measured: ดีขึ้น"); err != nil {
		t.Fatalf("second outcome: %v", err)
	}
	rec = recByID(t, root, id)
	if got := strField(rec.Front, "observed"); got != "note: re-measured: ดีขึ้น" {
		t.Fatalf("observed after re-measure = %q", got)
	}
	if rec.Uses != 0 {
		t.Fatalf("uses after second outcome = %d, want 0", rec.Uses)
	}

	// Unknown id and ambiguous prefix stay loud; no part is a usage error.
	if _, _, err := Outcome(root, "ffff0001", "x", "", ""); err == nil {
		t.Fatal("unknown id must fail")
	}
}

func TestOutcomeRequiresAPart(t *testing.T) {
	root := copyHome(t)
	gitInit(t, root)
	_, _, err := Outcome(root, "lesson.bbbb0001", "  ", "", "")
	if err == nil {
		t.Fatal("empty fixed/missed/note must be refused")
	}
	if code, ok := AsError(err); !ok || code != 2 {
		t.Fatalf("empty outcome parts: exit code = %d ok=%v, want usage 2", code, ok)
	}
}

func TestOutcomeRejectsOverlongSummary(t *testing.T) {
	root := copyHome(t)
	gitInit(t, root)
	long := strings.Repeat("x", 201)
	_, _, err := Outcome(root, "lesson.bbbb0001", long, "", "")
	if err == nil {
		t.Fatal("over-long observed must be refused, not silently truncated")
	}
	if !strings.Contains(err.Error(), "200") {
		t.Fatalf("error should name the cap, got: %v", err)
	}
}

// --- concurrent writers ------------------------------------------------------

func readRel(t *testing.T, root, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// waitBlockedOnLock returns once a goroutine running fn has reached the store
// lock. It polls goroutine stacks, so it waits for a state and not for a time.
func waitBlockedOnLock(t *testing.T, fn string) {
	t.Helper()
	buf := make([]byte, 1<<20)
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); runtime.Gosched() {
		for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
			if strings.Contains(g, fn+"(") && strings.Contains(g, "store.lockRoot(") {
				return
			}
		}
	}
	t.Fatalf("%s never reached the store lock", fn)
}

// A Touch working from a scan taken before an archive must not write the
// record back into the live tree.
func TestStaleTouchDoesNotResurrectArchivedRecord(t *testing.T) {
	root := copyHome(t)
	stale := recByID(t, root, "lesson.bbbb0001")
	if _, err := Archive(root, ArchiveOptions{Threshold: 1e9}); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if _, err := os.Stat(stale.Path); !os.IsNotExist(err) {
		t.Fatalf("precondition: %s must be archived, stat = %v", stale.Rel, err)
	}

	n, err := Touch(root, []store.Record{stale})
	if _, serr := os.Stat(stale.Path); !os.IsNotExist(serr) {
		t.Fatalf("stale touch resurrected %s (n=%d err=%v)", stale.Rel, n, err)
	}
	if err != nil || n != 0 {
		t.Fatalf("stale touch = %d, %v; want 0, nil", n, err)
	}
}

// A stale Touch changes last_used and nothing else: neither a newer scope nor
// a newer uses count is reverted.
func TestStaleTouchKeepsNewerFields(t *testing.T) {
	root := copyHome(t)
	const id = "lesson.bbbb0001"
	stale := recByID(t, root, id)
	fm := cloneFront(stale.Front)
	fm["scope"] = "project:moved"
	fm["uses"] = 3
	if err := rewriteRecord(stale.Path, stale.Body, fm); err != nil {
		t.Fatal(err)
	}

	n, err := Touch(root, []store.Record{stale})
	if err != nil || n != 1 {
		t.Fatalf("touch = %d, %v; want 1, nil", n, err)
	}
	got := recByID(t, root, id)
	if got.Scope != "project:moved" || got.Uses != 3 {
		t.Fatalf("stale touch reverted the record: scope=%q uses=%d, want project:moved / 3", got.Scope, got.Uses)
	}
	if lu := strField(got.Front, "last_used"); lu != today() {
		t.Fatalf("last_used = %q, want today", lu)
	}
}

// Touch rewrites the last_used line only; every other byte stays, including
// forms the codec would normalise.
func TestTouchChangesOnlyLastUsedBytes(t *testing.T) {
	root := copyHome(t)
	const rel = "lessons/hand-written.md"
	doc := "---\nid: lesson.eeee0101\nlayer: lesson\ntitle: 'hand written'\nscope: global\n" +
		"evidence: [\"one, two\", three]\nconfidence: \"0.9\"\ncreated: 2026-01-01\n" +
		"last_used: \"2026-01-02\"\nstatus: active\nsensitivity: internal\n---\n\nbody line\n\n"
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := Touch(root, []store.Record{recByID(t, root, "lesson.eeee0101")}); err != nil || n != 1 {
		t.Fatalf("touch = %d, %v; want 1, nil", n, err)
	}
	want := strings.Replace(doc, `last_used: "2026-01-02"`, "last_used: "+today(), 1)
	if got := readRel(t, root, rel); got != want {
		t.Fatalf("touch changed other bytes:\n got %q\nwant %q", got, want)
	}
}

// A path that now holds another record is not touched.
func TestTouchSkipsReplacedFile(t *testing.T) {
	root := copyHome(t)
	stale := recByID(t, root, "lesson.bbbb0001")
	doc := strings.Replace(readRel(t, root, stale.Rel), "lesson.bbbb0001", "lesson.eeee0102", 1)
	if err := os.WriteFile(stale.Path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := Touch(root, []store.Record{stale})
	if err != nil || n != 0 {
		t.Fatalf("touch = %d, %v; want 0, nil", n, err)
	}
	if got := readRel(t, root, stale.Rel); got != doc {
		t.Fatalf("touch wrote over another record:\n%s", got)
	}
}

// Supersede reads its records under the lock, so what another writer stored
// while it waited survives.
func TestSupersedeKeepsConcurrentWrite(t *testing.T) {
	root := copyHome(t)
	const oldID, newID = "lesson.bbbb0001", "lesson.bbbb0002"
	done := make(chan error, 1)
	err := store.WithLock(root, func() error {
		go func() { done <- Supersede(root, oldID, newID) }()
		waitBlockedOnLock(t, "domain.Supersede")
		for _, id := range []string{oldID, newID} {
			r := recByID(t, root, id)
			fm := cloneFront(r.Front)
			fm["uses"] = 7
			if werr := rewriteRecord(r.Path, r.Body, fm); werr != nil {
				return werr
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("supersede: %v", err)
	}
	for _, id := range []string{oldID, newID} {
		if got := recByID(t, root, id).Uses; got != 7 {
			t.Errorf("%s uses = %d, want 7 (concurrent write lost)", id, got)
		}
	}
	if got := recByID(t, root, oldID).Status; got != "superseded" {
		t.Fatalf("old status = %q, want superseded", got)
	}
}

func TestSupersedeSetsBothLinks(t *testing.T) {
	root := copyHome(t)
	const a, b, repl = "lesson.bbbb0001", "lesson.bbbb0002", "lesson.bbbb0003"
	for _, old := range []string{a, b} {
		if err := Supersede(root, old, repl); err != nil {
			t.Fatalf("supersede %s: %v", old, err)
		}
		if got := strField(recByID(t, root, old).Front, "superseded_by"); got != repl {
			t.Errorf("%s superseded_by = %q, want %q", old, got, repl)
		}
	}
	// The second supersede must not overwrite the first link.
	if got := strField(recByID(t, root, repl).Front, "supersedes"); got != a {
		t.Errorf("supersedes = %q, want the first link %q", got, a)
	}
}

// Add's supersede path re-reads the old record before rewriting it. The clock
// seam injects the other writer: Add reads the clock after its scan.
func TestAddSupersedeKeepsConcurrentWrite(t *testing.T) {
	root := copyHome(t)
	const oldID = "lesson.bbbb0001"
	prev := timeNow
	t.Cleanup(func() { timeNow = prev })
	cited := false
	timeNow = func() time.Time {
		if !cited {
			cited = true
			if _, err := Cite(root, oldID); err != nil {
				t.Errorf("concurrent cite: %v", err)
			}
		}
		return prev()
	}
	res := mustAdd(t, root, []string{"replacement", "for", "dedup", "base"},
		AddOptions{Title: "replacement lesson", Supersedes: oldID, NoCommit: true})
	if !cited {
		t.Fatal("the concurrent cite never ran")
	}
	got := recByID(t, root, oldID)
	if got.Uses != 1 {
		t.Fatalf("uses = %d, want 1 (concurrent cite lost)", got.Uses)
	}
	if got.Status != "superseded" || strField(got.Front, "superseded_by") != res.ID {
		t.Fatalf("status=%q superseded_by=%q, want superseded by %s", got.Status, strField(got.Front, "superseded_by"), res.ID)
	}
}
