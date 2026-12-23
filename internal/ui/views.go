// What a client may see of a record. Every endpoint builds its records here,
// so the withholding rule lives in one place.

package ui

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/priv"
	"github.com/atomsbaza/my-memory-engine/internal/recall"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

// isPrivate reports a record marked private or holding an age ciphertext. Files
// are not validated on read, so any marking other than the known open ones
// ("Private", "[private]", …) counts as private.
func isPrivate(r store.Record) bool {
	if r.Sensitivity == "private" || priv.IsEncrypted(r.Body) {
		return true
	}
	switch v, marked := r.Front["sensitivity"]; v {
	case "public", "internal", "quarantine":
		return false
	default:
		return marked
	}
}

// isHidden reports a record whose text is withheld: private ones until a
// reveal, quarantined ones for good.
func isHidden(r store.Record) bool { return isPrivate(r) || r.Sensitivity == "quarantine" }

// safeFrontKeys are the front-matter fields of a hidden record that carry no
// text from its body. Everything else, including title, evidence, problem,
// predicted, observed and unknown keys, is withheld.
var safeFrontKeys = []string{
	"id", "layer", "scope", "status", "sensitivity", "source", "created", "last_used", "expires",
	"reviewed_at", "confidence", "uses", "successes", "tags", "decay", "half_life", "supersedes",
	"superseded_by", "related", "contradicts", "valid_from", "valid_to", "archived_at",
}

// redact returns r without anything a hidden record must not show. Search and
// scoring over the result cannot tell that the hidden text matched.
func redact(r store.Record) store.Record {
	if !isHidden(r) {
		return r
	}
	front := map[string]any{}
	for k, v := range r.Front {
		if slices.Contains(safeFrontKeys, k) {
			front[k] = v
		}
	}
	r.Front, r.Body, r.Title = front, "", ""
	return r
}

// recordView is the record shape shared by the list, detail and recall
// responses.
type recordView struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"` // "" when withheld
	Layer        string   `json:"layer"`
	Scope        string   `json:"scope"`
	Status       string   `json:"status"`
	Sensitivity  string   `json:"sensitivity"`
	Source       string   `json:"source"`
	Created      string   `json:"created"`
	LastUsed     string   `json:"last_used"`
	Expires      string   `json:"expires"`
	ReviewedAt   string   `json:"reviewed_at"`
	Confidence   *float64 `json:"confidence"`
	Uses         int      `json:"uses"`
	Tags         []string `json:"tags"`
	Injections   int      `json:"injections"`
	Share        *float64 `json:"share"` // null when there are no recalls
	LastInjected string   `json:"last_injected"`
	Private      bool     `json:"private"`
}

func view(r store.Record, st recall.Stats) recordView {
	rs := st.Records[r.ID]
	v := recordView{
		ID: r.ID, Layer: r.Layer, Scope: r.Scope, Status: r.Status, Sensitivity: r.Sensitivity,
		Source: frontString(r, "source"), Created: r.Created, LastUsed: frontString(r, "last_used"),
		Expires: r.Expires, ReviewedAt: frontString(r, "reviewed_at"), Confidence: confidence(r),
		Uses: r.Uses, Tags: append([]string{}, r.Tags...), Injections: rs.Injections,
		LastInjected: stamp(rs.LastInjected), Private: isPrivate(r),
	}
	if v.Expires == "none" || v.Expires == "null" {
		v.Expires = ""
	}
	if st.Recalls > 0 {
		share := rs.Share
		v.Share = &share
	}
	v.Title = title(r)
	return v
}

// title is "" for a hidden record: a stored title is often the first line of
// the body, and nothing tells the two cases apart.
func title(r store.Record) string {
	if isHidden(r) {
		return ""
	}
	return r.TitleOrDerived()
}

func frontString(r store.Record, key string) string {
	s, _ := r.Front[key].(string)
	return s
}

func confidence(r store.Record) *float64 {
	switch v := r.Front["confidence"].(type) {
	case float64:
		return &v
	case int:
		f := float64(v)
		return &f
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f >= 0 && f <= 1 {
			return &f
		}
	}
	return nil
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

// snapshot is one consistent read of the home. It writes nothing.
type snapshot struct {
	recs  []store.Record // records with an id
	byID  map[string]store.Record
	log   *recall.Log
	stats recall.Stats
	flags []recall.Flag
}

func (s *Server) load() (snapshot, error) {
	all, err := store.Scan(s.opt.Root)
	if err != nil {
		return snapshot{}, failed("scan", err)
	}
	log, err := recall.Load(s.opt.Root)
	if err != nil {
		return snapshot{}, failed("recall log", err)
	}
	now := s.now()
	snap := snapshot{byID: map[string]store.Record{}, log: log, stats: log.Stats(now, recall.DefaultWindowDays)}
	for _, r := range all {
		if r.ID == "" {
			continue
		}
		snap.recs = append(snap.recs, r)
		if _, dup := snap.byID[r.ID]; !dup {
			snap.byID[r.ID] = r
		}
	}
	snap.flags = recall.Flags(snap.recs, log, snap.stats, now)
	return snap, nil
}

// queued reports whether a flag belongs to the default queue: a record whose
// only problem is missing evidence would swamp it.
func queued(f recall.Flag) bool {
	return len(f.Reasons) != 1 || f.Reasons[0] != "no_evidence"
}

func (s snapshot) queueSize() int {
	n := 0
	for _, f := range s.flags {
		if queued(f) {
			n++
		}
	}
	return n
}

func (s snapshot) reasons(id string) []string {
	for _, f := range s.flags {
		if f.ID == id {
			return append([]string{}, f.Reasons...)
		}
	}
	return []string{}
}
