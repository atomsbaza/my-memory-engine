// The read endpoints: status, inbox, record list, detail, reveal and history,
// sessions. None of them writes to the home.

package ui

import (
	"bytes"
	"cmp"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
	"github.com/atomsbaza/my-memory-engine/internal/index"
	"github.com/atomsbaza/my-memory-engine/internal/priv"
	"github.com/atomsbaza/my-memory-engine/internal/schema"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

const (
	defaultListLimit    = 50
	defaultSessionLimit = 30
	maxLimit            = 200
	maxSearchRunes      = 1000
)

// idQuery is a query that names a record: a whole or partial id. A plain word
// such as "lesson" is not one.
var idQuery = regexp.MustCompile(`^([a-z]+\.[0-9a-f]*|[0-9a-f]{6,})$`)

// reasonNames are the review reasons recall.Flags reports.
var reasonNames = []string{"expired", "over_injected", "never_injected", "no_evidence"}

// ---------------------------------------------------------------------------
// GET /api/status
// ---------------------------------------------------------------------------

type statusView struct {
	Store   storeView `json:"store"`
	Version string    `json:"version"`
	Counts  struct {
		Records int `json:"records"`
		Inbox   int `json:"inbox"`
	} `json:"counts"`
	Handled           int  `json:"handled"`
	CanUndo           bool `json:"can_undo"`
	ScopeEffective    bool `json:"scope_effective"`
	LogIgnored        bool `json:"log_ignored"`
	MalformedLogLines int  `json:"malformed_log_lines"`
}

func (s *Server) getStatus(_ http.ResponseWriter, r *http.Request) (any, error) {
	snap, err := s.load()
	if err != nil {
		return nil, err
	}
	out := statusView{Version: s.opt.Version, MalformedLogLines: snap.log.Malformed}
	out.Store, out.LogIgnored, err = s.gitStatus(r.Context())
	if err != nil {
		return nil, failed("git status", err)
	}
	out.Counts.Records = len(snap.recs)
	out.Counts.Inbox = snap.queueSize()
	// Changing a scope only matters when most recalls carry one.
	out.ScopeEffective = snap.stats.ScopedShare >= 0.5
	s.writeMu.Lock()
	out.Handled, out.CanUndo = s.handled, len(s.undo) > 0
	s.writeMu.Unlock()
	return out, nil
}

// ---------------------------------------------------------------------------
// GET /api/inbox
// ---------------------------------------------------------------------------

type inboxItem struct {
	recordView
	Reasons     []string `json:"reasons"`
	Recommended []string `json:"recommended"`
}

func (s *Server) getInbox(_ http.ResponseWriter, r *http.Request) (any, error) {
	reason := r.URL.Query().Get("reason")
	if reason != "" && !slices.Contains(reasonNames, reason) {
		return nil, badRequest("reason ไม่รู้จัก")
	}
	snap, err := s.load()
	if err != nil {
		return nil, err
	}
	byReason := map[string]int{}
	for _, name := range reasonNames {
		byReason[name] = 0
	}
	items := []inboxItem{}
	for _, f := range snap.flags {
		for _, name := range f.Reasons {
			byReason[name]++
		}
		if (reason == "" && queued(f)) || slices.Contains(f.Reasons, reason) {
			items = append(items, inboxItem{
				recordView:  view(snap.byID[f.ID], snap.stats),
				Reasons:     append([]string{}, f.Reasons...),
				Recommended: append([]string{}, f.Recommended...),
			})
		}
	}
	return map[string]any{
		"items": items, "total": len(items), "by_reason": byReason,
		"recalls": snap.stats.Recalls, "window_days": snap.stats.WindowDays,
	}, nil
}

// ---------------------------------------------------------------------------
// GET /api/records
// ---------------------------------------------------------------------------

func (s *Server) getRecords(_ http.ResponseWriter, r *http.Request) (any, error) {
	q := r.URL.Query()
	limit, err := intParam(q.Get("limit"), defaultListLimit)
	if err != nil {
		return nil, err
	}
	offset, err := intParam(q.Get("offset"), 0)
	if err != nil {
		return nil, err
	}
	if limit == 0 {
		limit = defaultListLimit
	}
	limit = min(limit, maxLimit)
	flagFilter := q["flag"]
	for _, f := range flagFilter {
		if !slices.Contains(reasonNames, f) {
			return nil, badRequest("flag ไม่รู้จัก")
		}
	}
	query := strings.TrimSpace(q.Get("q"))
	if len([]rune(query)) > maxSearchRunes {
		return nil, badRequest("คำค้นยาวเกินไป")
	}
	snap, err := s.load()
	if err != nil {
		return nil, err
	}

	facets := map[string]map[string]int{"layer": {}, "scope": {}, "source": {}, "status": {}}
	for _, rec := range snap.recs {
		for name, value := range map[string]string{
			"layer": rec.Layer, "scope": rec.Scope, "source": frontString(rec, "source"), "status": rec.Status,
		} {
			if value != "" {
				facets[name][value]++
			}
		}
	}

	var ordered []store.Record
	if query != "" {
		if ordered, err = s.search(snap.recs, query); err != nil {
			return nil, failed("search", err)
		}
	} else {
		ordered = slices.Clone(snap.recs)
		slices.SortStableFunc(ordered, func(a, b store.Record) int {
			return cmp.Or(cmp.Compare(frontString(b, "last_used"), frontString(a, "last_used")), cmp.Compare(a.ID, b.ID))
		})
	}

	statuses := q["status"]
	if len(statuses) == 0 {
		statuses = []string{"active"}
	}
	wants := func(filter []string, value string) bool {
		return len(filter) == 0 || slices.Contains(filter, value)
	}
	var matched []store.Record
	for _, rec := range ordered {
		if !wants(q["layer"], rec.Layer) || !wants(q["scope"], rec.Scope) || !wants(q["source"], frontString(rec, "source")) {
			continue
		}
		if !slices.Contains(statuses, "all") && !slices.Contains(statuses, rec.Status) {
			continue
		}
		if len(flagFilter) > 0 && !slices.ContainsFunc(snap.reasons(rec.ID), func(n string) bool { return slices.Contains(flagFilter, n) }) {
			continue
		}
		matched = append(matched, rec)
	}
	items := []recordView{}
	first := min(offset, len(matched))
	for _, rec := range matched[first:min(first+limit, len(matched))] {
		items = append(items, view(rec, snap.stats))
	}
	return map[string]any{"items": items, "total": len(matched), "facets": facets}, nil
}

func intParam(value string, fallback int) (int, error) {
	if value == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 || n > 1<<30 {
		return 0, badRequest("ตัวเลขไม่ถูกต้อง")
	}
	return n, nil
}

// search ranks every record with the engine search over the redacted set, so
// hidden text cannot match. Records whose id contains the query come first. No
// embeddings are used and no index is created.
func (s *Server) search(recs []store.Record, query string) ([]store.Record, error) {
	sch, err := schema.LoadSchema(s.opt.Root)
	if err != nil {
		return nil, err
	}
	visible := make([]store.Record, len(recs))
	for i, r := range recs {
		visible[i] = redact(r)
	}
	opt := domain.SelectOptions{
		Query: query, Limit: len(recs), IncludeInactive: true, IncludeQuarantine: true, Scoring: &sch.Scoring,
	}
	if _, serr := os.Stat(index.IndexPath(s.opt.Root)); serr == nil {
		ix, err := index.Open(index.IndexPath(s.opt.Root))
		if err != nil {
			return nil, err
		}
		defer ix.Close()
		hidden := hiddenIDs(recs)
		opt.FTS = withoutIDs(ix.Search, hidden)
		opt.LoadEdges = withoutSources(ix.Edges, hidden)
		opt.Indexed = true
	}
	hits, err := domain.SelectFrom(visible, opt)
	if err != nil {
		return nil, err
	}

	byID := map[string]store.Record{}
	for _, r := range recs {
		byID[r.ID] = r
	}
	out := []store.Record{}
	seen := map[string]bool{}
	add := func(id string) {
		if r, ok := byID[id]; ok && !seen[id] {
			seen[id] = true
			out = append(out, r)
		}
	}
	if low := strings.ToLower(query); idQuery.MatchString(low) {
		for _, r := range recs {
			if strings.Contains(r.ID, low) {
				add(r.ID)
			}
		}
	}
	for _, r := range hits {
		add(r.ID)
	}
	return out, nil
}

func hiddenIDs(recs []store.Record) map[string]bool {
	out := map[string]bool{}
	for _, r := range recs {
		if isHidden(r) {
			out[r.ID] = true
		}
	}
	return out
}

// withoutIDs drops hidden records from a rank list built from their full text.
func withoutIDs(rank func(string, int) ([]string, error), hidden map[string]bool) func(string, int) ([]string, error) {
	if rank == nil {
		return nil
	}
	return func(query string, limit int) ([]string, error) {
		ids, err := rank(query, limit)
		return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return hidden[id] }), err
	}
}

// withoutSources drops the graph edges that come from a hidden record's body.
func withoutSources(edges func() ([][2]string, error), hidden map[string]bool) func() ([][2]string, error) {
	if edges == nil {
		return nil
	}
	return func() ([][2]string, error) {
		all, err := edges()
		return slices.DeleteFunc(slices.Clone(all), func(e [2]string) bool { return hidden[e[0]] }), err
	}
}

// ---------------------------------------------------------------------------
// GET /api/records/{id}
// ---------------------------------------------------------------------------

type linkView struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

type detailView struct {
	recordView
	Body         string         `json:"body"`
	BodyHidden   bool           `json:"body_hidden"`
	Revealable   bool           `json:"revealable"`
	Front        map[string]any `json:"front"`
	Reasons      []string       `json:"reasons"`
	Supersedes   []linkView     `json:"supersedes"`
	SupersededBy *linkView      `json:"superseded_by"`
	ByAgent      map[string]int `json:"by_agent"`
	Recalls      int            `json:"recalls"`
	WindowDays   int            `json:"window_days"`
}

// shownFields are already fields of recordView and stay out of "front".
var shownFields = []string{
	"id", "title", "layer", "scope", "status", "sensitivity", "source", "created", "last_used",
	"expires", "reviewed_at", "confidence", "uses", "tags",
}

func extraFront(r store.Record) map[string]any {
	out := map[string]any{}
	for k, v := range r.Front {
		if !slices.Contains(shownFields, k) {
			out[k] = v
		}
	}
	return out
}

func (s *Server) record(r *http.Request) (snapshot, store.Record, error) {
	snap, err := s.load()
	if err != nil {
		return snapshot{}, store.Record{}, err
	}
	rec, ok := snap.byID[r.PathValue("id")]
	if !ok {
		return snapshot{}, store.Record{}, errNotFound
	}
	return snap, rec, nil
}

func (s *Server) getRecord(_ http.ResponseWriter, r *http.Request) (any, error) {
	snap, rec, err := s.record(r)
	if err != nil {
		return nil, err
	}
	link := func(id string) linkView {
		if other, ok := snap.byID[id]; ok {
			return linkView{ID: id, Title: title(other), Status: other.Status}
		}
		return linkView{ID: id} // archived or unknown
	}
	out := detailView{
		recordView: view(rec, snap.stats),
		BodyHidden: isHidden(rec),
		Revealable: domain.IsPrivate(rec) && rec.Sensitivity != "quarantine",
		Front:      extraFront(redact(rec)),
		Reasons:    snap.reasons(rec.ID),
		Supersedes: []linkView{},
		ByAgent:    map[string]int{},
		Recalls:    snap.stats.Recalls,
		WindowDays: snap.stats.WindowDays,
	}
	out.Body = redact(rec).Body
	for _, id := range frontList(rec, "supersedes") {
		out.Supersedes = append(out.Supersedes, link(id))
	}
	if ids := frontList(rec, "superseded_by"); len(ids) > 0 {
		l := link(ids[0])
		out.SupersededBy = &l
	}
	for agent, n := range snap.stats.Records[rec.ID].ByAgent {
		out.ByAgent[agent] = n
	}
	return out, nil
}

// frontList reads a field holding one id or a list of them.
func frontList(r store.Record, key string) []string {
	switch v := r.Front[key].(type) {
	case string:
		if v != "" && v != "none" && v != "null" {
			return []string{v}
		}
	case []string:
		return v
	}
	return nil
}

// ---------------------------------------------------------------------------
// POST /api/records/{id}/reveal
// ---------------------------------------------------------------------------

// postReveal shows one private record. The plaintext exists only in the
// response; nothing is written.
func (s *Server) postReveal(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := noBody(w, r); err != nil {
		return nil, err
	}
	_, rec, err := s.record(r)
	if err != nil {
		return nil, err
	}
	if rec.Sensitivity == "quarantine" {
		return nil, apiErr(http.StatusForbidden, "forbidden", "record ที่ quarantine เปิดดูไม่ได้")
	}
	body := rec.Body
	if priv.IsEncrypted(body) {
		ids, err := priv.IdentitiesFromEnv()
		if err != nil || len(ids) == 0 {
			return nil, apiErr(http.StatusConflict, "conflict", "ยังไม่ได้ตั้ง key — ตั้ง MEM_AGE_KEY หรือ MEM_AGE_KEY_FILE แล้วรัน mem ui ใหม่")
		}
		if body, err = priv.Decrypt(body, ids); err != nil {
			return nil, apiErr(http.StatusConflict, "conflict", "ถอดรหัสไม่สำเร็จ — key ไม่ตรงหรือข้อมูลเสียหาย")
		}
	}
	return map[string]any{"title": rec.TitleOrDerived(), "body": body, "front": extraFront(rec)}, nil
}

func noBody(w http.ResponseWriter, r *http.Request) error {
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, http.MaxBytesReader(w, r.Body, maxJSONBody)); err != nil {
		return bodyError(err)
	}
	if buf.Len() > 0 {
		return badRequest("endpoint นี้ไม่รับ body")
	}
	return nil
}

// ---------------------------------------------------------------------------
// GET /api/records/{id}/history
// ---------------------------------------------------------------------------

type commitView struct {
	SHA     string `json:"sha"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
}

func (s *Server) getHistory(_ http.ResponseWriter, r *http.Request) (any, error) {
	_, rec, err := s.record(r)
	if err != nil {
		return nil, err
	}
	commits, err := s.gitHistory(r.Context(), rec.Rel)
	if err != nil {
		return nil, failed("git log", err)
	}
	if isHidden(rec) {
		// Commit subjects quote the title, which may be a line of the body.
		for i := range commits {
			commits[i].Subject = "(ซ่อน subject)"
		}
	}
	return map[string]any{"commits": commits}, nil
}

// ---------------------------------------------------------------------------
// GET /api/sessions
// ---------------------------------------------------------------------------

type sessionRecord struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	Score  float64 `json:"score"`
	Exists bool    `json:"exists"`
}

type sessionView struct {
	Time    string          `json:"time"`
	Event   string          `json:"event"`
	Agent   string          `json:"agent"`
	Scope   string          `json:"scope"`
	Prompt  string          `json:"prompt"`
	Records []sessionRecord `json:"records"`
}

func (s *Server) getSessions(_ http.ResponseWriter, r *http.Request) (any, error) {
	limit, err := intParam(r.URL.Query().Get("limit"), defaultSessionLimit)
	if err != nil {
		return nil, err
	}
	if limit == 0 {
		limit = defaultSessionLimit
	}
	limit = min(limit, maxLimit)
	snap, err := s.load()
	if err != nil {
		return nil, err
	}
	items := []sessionView{}
	for _, e := range snap.log.Sessions(0) {
		if e.Event != "user-prompt" { // session-start rows have no prompt to replay
			continue
		}
		v := sessionView{Time: stamp(e.Time), Event: e.Event, Agent: e.Agent, Scope: e.Scope, Prompt: e.Prompt, Records: []sessionRecord{}}
		if v.Scope == "-" { // the log's spelling of "no scope"
			v.Scope = ""
		}
		for i, id := range e.IDs {
			rec := sessionRecord{ID: id}
			if i < len(e.Scores) {
				rec.Score = e.Scores[i]
			}
			if other, ok := snap.byID[id]; ok {
				rec.Title, rec.Exists = title(other), true
			}
			v.Records = append(v.Records, rec)
		}
		items = append(items, v)
		if len(items) == limit {
			break
		}
	}
	return map[string]any{"items": items}, nil
}
