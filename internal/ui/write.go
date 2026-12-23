// The POST endpoints with a JSON body: session, actions and undo, and the
// Recall Inspector.

package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
	"github.com/atomsbaza/my-memory-engine/internal/hook"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

// decodeJSON reads one JSON object with no unknown fields and nothing after it.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return badRequest("ต้องส่ง Content-Type: application/json")
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxJSONBody))
	if err != nil {
		return bodyError(err)
	}
	if trimmed := bytes.TrimSpace(data); len(trimmed) == 0 || trimmed[0] != '{' {
		return badRequest("body ต้องเป็น JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return badRequest("JSON ไม่ถูกต้อง")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return badRequest("มีข้อมูลเกินหลัง JSON")
	}
	return nil
}

func bodyError(err error) error {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return apiErr(http.StatusRequestEntityTooLarge, "too_large", "request ใหญ่เกินไป")
	}
	return badRequest("อ่าน request ไม่สำเร็จ")
}

func (s *Server) postSession(w http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return nil, err
	}
	token, ok := s.exchange(req.Code)
	if !ok {
		return nil, apiErr(http.StatusUnauthorized, "unauthorized", "ลิงก์ใช้ไม่ได้หรือหมดอายุ — กด Enter ใน terminal เพื่อรับลิงก์ใหม่")
	}
	return map[string]string{"token": token}, nil
}

// ---------------------------------------------------------------------------
// Actions and undo
// ---------------------------------------------------------------------------

const undoDepth = 20

type changeView struct {
	ID        string `json:"id"`
	Action    string `json:"action"`
	Committed bool   `json:"committed"`
	Reason    string `json:"reason"`
}

// commitReason turns git's own words, which hold paths and output, into one of
// a few fixed messages. The full line is in .memory/runtime.log.
func commitReason(c domain.Change) string {
	switch r := c.Reason; {
	case c.Committed:
		return ""
	case strings.Contains(r, "not a git repository"):
		return "home นี้ไม่ใช่ git repository"
	case strings.Contains(r, "git unavailable"):
		return "ไม่พบ git ในเครื่อง"
	case strings.Contains(r, "index.lock"):
		return "git index ถูกล็อกอยู่"
	case strings.Contains(r, "rebase/merge"):
		return "git กำลัง rebase/merge อยู่"
	case strings.Contains(r, "reindex:"):
		return "reindex ไม่สำเร็จ (ดู .memory/runtime.log)"
	}
	return "git commit ไม่สำเร็จ (ดู .memory/runtime.log)"
}

// curationError maps a refusal to the contract codes.
func curationError(err error) error {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return errNotFound
	case errors.Is(err, domain.ErrChanged):
		return apiErr(http.StatusConflict, "changed", "record ถูกแก้หลังการกระทำนี้ จึงยกเลิกไม่ได้")
	case errors.Is(err, domain.ErrGitBusy):
		return apiErr(http.StatusConflict, "git_busy", "git กำลัง rebase/merge อยู่ — ทำให้จบก่อน")
	case errors.Is(err, domain.ErrInvalid):
		return badRequest("ทำรายการนี้กับ record นี้ไม่ได้")
	case strings.Contains(err.Error(), "คืนค่าเดิมไม่ได้"):
		// A half-applied change must not look like a plain failure.
		return apiErr(http.StatusInternalServerError, "internal",
			"เขียนไม่สำเร็จและคืนค่าเดิมไม่ได้ — มีไฟล์ถูกแก้ค้างอยู่ ตรวจด้วย git status และ mem verify")
	}
	return failed("curate", err)
}

func (s *Server) postAction(w http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		Action string `json:"action"`
		Scope  string `json:"scope"`
		With   string `json:"with"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return nil, err
	}
	if (req.Scope != "") != (req.Action == "scope") || (req.With != "") != (req.Action == "supersede") {
		return nil, badRequest("scope ใช้กับ action scope และ with ใช้กับ action supersede เท่านั้น")
	}
	if req.Scope != "" && store.Guard(req.Scope) != nil {
		return nil, badRequest("scope ไม่ถูกต้อง")
	}
	id, root := r.PathValue("id"), s.opt.Root
	var apply func() (domain.Change, error)
	switch req.Action {
	case "keep":
		apply = func() (domain.Change, error) { return domain.MarkReviewed(root, id) }
	case "cite":
		apply = func() (domain.Change, error) { return domain.CiteOne(root, id) }
	case "archive":
		apply = func() (domain.Change, error) { return domain.ArchiveOne(root, id) }
	case "scope":
		apply = func() (domain.Change, error) { return domain.SetScope(root, id, req.Scope) }
	case "supersede":
		apply = func() (domain.Change, error) { return domain.SupersedeOne(root, id, req.With) }
	default:
		return nil, badRequest("action ไม่รู้จัก")
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closed {
		return nil, errClosed
	}
	change, err := apply()
	if err != nil {
		return nil, curationError(err)
	}
	s.handled++
	s.undo = append(s.undo, change)
	if len(s.undo) > undoDepth {
		s.undo = slices.Delete(s.undo, 0, len(s.undo)-undoDepth)
	}
	return map[string]any{
		"change":       changeView{change.ID, change.Action, change.Committed, commitReason(change)},
		"handled":      s.handled,
		"can_undo":     true,
		"leaves_inbox": req.Action != "scope",
	}, nil
}

func (s *Server) postUndo(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := noBody(w, r); err != nil {
		return nil, err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closed {
		return nil, errClosed
	}
	if len(s.undo) == 0 {
		return nil, apiErr(http.StatusConflict, "conflict", "ไม่มีอะไรให้ undo")
	}
	last := len(s.undo) - 1
	undone, err := domain.UndoChange(s.opt.Root, s.undo[last])
	if err != nil {
		// Only a record that moved on makes the entry useless.
		if errors.Is(err, domain.ErrChanged) {
			s.undo = slices.Delete(s.undo, last, len(s.undo))
		}
		return nil, curationError(err)
	}
	s.undo = slices.Delete(s.undo, last, len(s.undo))
	s.handled--
	return map[string]any{
		"undone":   changeView{undone.ID, undone.Action, undone.Committed, commitReason(undone)},
		"handled":  s.handled,
		"can_undo": len(s.undo) > 0,
	}, nil
}

// ---------------------------------------------------------------------------
// Recall Inspector
// ---------------------------------------------------------------------------

const (
	otherRecords = 10
	// nearZero is the lowest usable threshold: 0 would mean the default.
	nearZero = math.SmallestNonzeroFloat64
)

type partView struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}

type scoredView struct {
	recordView
	Score     float64    `json:"score"`
	Parts     []partView `json:"parts"`
	Decay     float64    `json:"decay"`
	Rendered  string     `json:"rendered"`
	CutReason string     `json:"cut_reason"`
}

type recallView struct {
	TooShort     bool         `json:"too_short"`
	Dense        string       `json:"dense"`
	Indexed      bool         `json:"indexed"`
	Threshold    float64      `json:"threshold"`
	Limit        int          `json:"limit"`
	BudgetChars  int          `json:"budget_chars"`
	UsedChars    int          `json:"used_chars"`
	RenderedText string       `json:"rendered_text"`
	Picked       []scoredView `json:"picked"`
	Others       []scoredView `json:"others"`
}

func (s *Server) postRecall(w http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		Prompt string `json:"prompt"`
		Scope  string `json:"scope"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return nil, err
	}
	prompt := strings.TrimSpace(req.Prompt)
	if runes := []rune(prompt); len(runes) > hook.PromptCap {
		prompt = string(runes[:hook.PromptCap])
	}
	snap, err := s.load()
	if err != nil {
		return nil, err
	}
	sel, err := s.opt.Recall(prompt, strings.TrimSpace(req.Scope))
	if err != nil {
		return nil, failed("recall", err)
	}
	defer sel.Close()

	out := recallView{
		TooShort: len(hook.ContentTokens(prompt)) < 2,
		Dense:    sel.Dense, Indexed: sel.Options.Indexed,
		Threshold: sel.Options.Threshold, Limit: sel.Options.Limit,
		BudgetChars: hook.BudgetUserPrompt,
		Picked:      []scoredView{}, Others: []scoredView{},
	}
	if out.TooShort { // the hook stops before selecting
		return out, nil
	}

	score := func(rec store.Record) scoredView {
		// Scored on the redacted record: the numbers must not show that
		// hidden text matched.
		v := redact(rec)
		sv := scoredView{
			recordView: view(rec, snap.stats),
			Score:      domain.Score(v, prompt, sel.Options.Scope, *sel.Options.Scoring),
			Decay:      v.Decay,
			Parts:      []partView{},
		}
		for _, p := range domain.ScoreParts(v, prompt, sel.Options.Scope, *sel.Options.Scoring) {
			sv.Parts = append(sv.Parts, partView{p.Name, p.Value})
		}
		return sv
	}

	picked := map[string]bool{}
	records := make([]store.Record, len(sel.Picked))
	for i, p := range sel.Picked {
		records[i] = p.Rec
		picked[p.Rec.ID] = true
		out.Picked = append(out.Picked, score(p.Rec))
	}
	var rendered []string
	out.RenderedText, out.UsedChars, rendered = renderRecall(records)
	for i := range out.Picked {
		out.Picked[i].Rendered = rendered[i]
	}

	// The near misses, from a second selection that can only see what the
	// client may see.
	hidden := hiddenIDs(sel.Records)
	visible := domain.WithoutPrivate(sel.Records) // the hook never picks those
	byID := map[string]store.Record{}
	for i, rec := range visible {
		visible[i] = redact(rec)
		byID[rec.ID] = rec
	}
	opt := sel.Options
	opt.Threshold, opt.Limit = nearZero, max(len(sel.Records), 1)
	opt.FTS = withoutIDs(opt.FTS, hidden)
	opt.Dense = withoutIDs(opt.Dense, hidden)
	opt.LoadEdges = withoutSources(opt.LoadEdges, hidden)
	all, err := domain.PickForQuery(visible, opt)
	if err != nil {
		return nil, failed("recall", err)
	}
	for _, p := range all {
		if picked[p.Rec.ID] || len(out.Others) == otherRecords {
			continue
		}
		sv := score(byID[p.Rec.ID])
		sv.Rendered, sv.CutReason = "none", "over_limit"
		if sv.Score < sel.Options.Threshold {
			sv.CutReason = "below_threshold"
		}
		out.Others = append(out.Others, sv)
	}
	return out, nil
}

// renderRecall returns the block the hook would inject with private text
// withheld, the size of the real block, and how much of each record survived
// the character budget.
func renderRecall(records []store.Record) (text string, used int, rendered []string) {
	block := domain.RenderRecallBody(records, hook.BudgetUserPrompt)
	used = utf8.RuneCountInString(block)

	full := domain.RenderRecallBody(records, math.MaxInt32)
	kept := []rune(block)
	cut := block != full
	if cut {
		kept = []rune(strings.TrimSuffix(block, " …"))
	}

	var lines []string
	private := false
	start := 0
	for _, r := range records {
		line := []rune(domain.RenderRecallBody([]store.Record{r}, math.MaxInt32))
		end := start + len(line)
		state := "none"
		switch {
		case end <= len(kept):
			state = "full"
		case start < len(kept):
			state = "partial"
		}
		rendered = append(rendered, state)
		if state != "none" {
			shown := string(line[:min(len(line), len(kept)-start)])
			if isHidden(r) {
				private, shown = true, "- (ซ่อนเนื้อหาส่วนตัว)  [id: "+r.ID+"]"
			}
			lines = append(lines, shown)
		}
		start = end + 1 // the newline between records
	}
	if !private {
		return block, used, rendered
	}
	text = strings.Join(lines, "\n")
	if cut {
		text += " …"
	}
	return text, used, rendered
}
