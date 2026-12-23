package recall

import (
	"slices"
	"testing"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/codec"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

func date(daysBack int) string { return daysAgo(daysBack).Format("2006-01-02") }

// rec is a fresh, fully evidenced lesson that no rule flags on an empty log.
func rec(id string, mods ...func(*store.Record)) store.Record {
	r := store.Record{
		ID: id, Layer: "lesson", Status: "active", Created: date(1), Expires: "none",
		Front: codec.Frontmatter{"confidence": "1.0"},
	}
	for _, m := range mods {
		m(&r)
	}
	return r
}

func layer(l string) func(*store.Record)  { return func(r *store.Record) { r.Layer = l } }
func status(s string) func(*store.Record) { return func(r *store.Record) { r.Status = s } }
func created(n int) func(*store.Record)   { return func(r *store.Record) { r.Created = date(n) } }
func expires(n int) func(*store.Record)   { return func(r *store.Record) { r.Expires = date(n) } }
func body(s string) func(*store.Record)   { return func(r *store.Record) { r.Body = s } }
func reviewed(n int) func(*store.Record) {
	return func(r *store.Record) { r.Front["reviewed_at"] = date(n) }
}
func front(k string, v any) func(*store.Record) {
	return func(r *store.Record) { r.Front[k] = v }
}

// recallLines is total user-prompt rows of which the first hits contain id.
func recallLines(id string, hits, total int) []string {
	lines := make([]string, 0, total)
	for i := range total {
		var ids []string
		if i < hits {
			ids = []string{id}
		}
		lines = append(lines, inject(daysAgo(1), "user-prompt", "claude", "-", ids...))
	}
	return lines
}

func flagsFor(l *Log, recs ...store.Record) []Flag {
	return Flags(recs, l, l.Stats(now, 30), now)
}

// reasons returns the reasons of the only record flagged, nil when unflagged.
func reasons(t *testing.T, l *Log, r store.Record) []string {
	t.Helper()
	got := flagsFor(l, r)
	switch len(got) {
	case 0:
		return nil
	case 1:
		return got[0].Reasons
	}
	t.Fatalf("%d flags for one record: %+v", len(got), got)
	return nil
}

func expect(t *testing.T, name string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: reasons = %v, want %v", name, got, want)
	}
}

func TestOverInjectedBoundaries(t *testing.T) {
	const id = "lesson.hot"
	for _, c := range []struct {
		name        string
		hits, total int
		want        []string
	}{
		{"49 recalls", 49, 49, nil},
		{"50 recalls", 50, 50, []string{"over_injected"}},
		{"share 0.18 at 50", 9, 50, nil},
		{"share 0.20 at 50", 10, 50, []string{"over_injected"}},
		{"share 0.19", 19, 100, nil},
		{"share 0.20", 20, 100, []string{"over_injected"}},
	} {
		expect(t, c.name, reasons(t, logOf(t, recallLines(id, c.hits, c.total)...), rec(id)), c.want...)
	}
}

func TestRulesAreNeverOverInjected(t *testing.T) {
	l := logOf(t, recallLines("rule.hot", 60, 60)...)
	expect(t, "rule", reasons(t, l, rec("rule.hot", layer("rule"))))
}

func TestNeverInjectedBoundaries(t *testing.T) {
	other := func(age int) *Log { return logOf(t, inject(daysAgo(age), "session-start", "a", "-", "lesson.other")) }
	long := other(60)
	expect(t, "created 29 days", reasons(t, long, rec("lesson.x", created(29))))
	expect(t, "created 30 days", reasons(t, long, rec("lesson.x", created(30))), "never_injected")
	expect(t, "log 29 days", reasons(t, other(29), rec("lesson.x", created(90))))
	expect(t, "log 30 days", reasons(t, other(30), rec("lesson.x", created(90))), "never_injected")
	expect(t, "empty log", reasons(t, &Log{}, rec("lesson.x", created(90))))
	for _, l := range []string{"decision", "handoff"} {
		expect(t, l, reasons(t, long, rec(l+".x", layer(l), created(90))), "never_injected")
	}
	for _, l := range []string{"rule", "project", "knowledge"} {
		expect(t, l, reasons(t, long, rec(l+".x", layer(l), created(90))))
	}
	// Any inject row counts, however old and whatever the event.
	seen := logOf(t, inject(daysAgo(200), "session-start", "a", "-", "lesson.x"))
	expect(t, "injected long ago", reasons(t, seen, rec("lesson.x", created(300))))
}

func TestExpiredAndReviewedAt(t *testing.T) {
	l := &Log{}
	expect(t, "expires today", reasons(t, l, rec("a", expires(0))))
	expect(t, "expired yesterday", reasons(t, l, rec("a", expires(1))), "expired")
	expect(t, "no expiry", reasons(t, l, rec("a", func(r *store.Record) { r.Expires = "" })))
	expect(t, "reviewed before expiry", reasons(t, l, rec("a", expires(10), reviewed(11))), "expired")
	expect(t, "reviewed on expiry day", reasons(t, l, rec("a", expires(10), reviewed(10))))
	expect(t, "reviewed after expiry", reasons(t, l, rec("a", expires(10), reviewed(9))))
	expect(t, "after expiry but stale review", reasons(t, l, rec("a", expires(100), reviewed(95))), "expired")
}

func TestReviewedAtSuppressesFor90Days(t *testing.T) {
	l := logOf(t, inject(daysAgo(200), "session-start", "a", "-", "lesson.other"))
	weak := front("confidence", "0.5")
	expect(t, "89 days", reasons(t, l, rec("a", created(300), weak, reviewed(89))))
	expect(t, "90 days", reasons(t, l, rec("a", created(300), weak, reviewed(90))), "never_injected", "no_evidence")
	hot := logOf(t, recallLines("lesson.hot", 50, 50)...)
	expect(t, "over_injected, reviewed", reasons(t, hot, rec("lesson.hot", reviewed(1))))
	// A review from before the expiry keeps suppressing the other reasons only.
	expect(t, "expired, others suppressed", reasons(t, l, rec("a", created(300), weak, expires(5), reviewed(20))), "expired")
}

func TestNoEvidence(t *testing.T) {
	l := &Log{}
	weak := front("confidence", "0.9")
	expect(t, "weak", reasons(t, l, rec("a", weak)), "no_evidence")
	expect(t, "float confidence", reasons(t, l, rec("a", front("confidence", 0.5))), "no_evidence")
	expect(t, "certain", reasons(t, l, rec("a")))
	expect(t, "no confidence", reasons(t, l, rec("a", func(r *store.Record) { delete(r.Front, "confidence") })))
	expect(t, "evidence list", reasons(t, l, rec("a", weak, front("evidence", []string{"ran it"}))))
	expect(t, "evidence scalar", reasons(t, l, rec("a", weak, front("evidence", "ran it"))))
	expect(t, "empty evidence list", reasons(t, l, rec("a", weak, front("evidence", []string{}))), "no_evidence")
	for _, section := range []string{
		"**Rule.** x\n\n**Evidence.** test output", "## Evidence\n\n- log", "- **Evidence:** log", "Evidence: log",
	} {
		expect(t, section, reasons(t, l, rec("a", weak, body(section))))
	}
	expect(t, "prose mention", reasons(t, l, rec("a", weak, body("there is no Evidence for this"))), "no_evidence")
}

func TestOnlyActiveRecordsAreFlagged(t *testing.T) {
	for _, s := range []string{"superseded", "archived"} {
		expect(t, s, reasons(t, &Log{}, rec("a", status(s), expires(5), front("confidence", "0.1"))))
	}
}

func TestOneFlagPerRecordOrderedByReasonThenShare(t *testing.T) {
	lines := []string{inject(daysAgo(60), "session-start", "a", "-", "lesson.cool", "lesson.hot")}
	for i := range 100 {
		ids := []string{"lesson.hot"}
		if i < 30 {
			ids = append(ids, "lesson.cool")
		}
		lines = append(lines, inject(daysAgo(1), "user-prompt", "a", "-", ids...))
	}
	l := logOf(t, lines...)
	got := flagsFor(l,
		rec("lesson.weak", front("confidence", "0.5")),
		rec("lesson.unused", created(90)),
		rec("lesson.cool"),
		rec("lesson.hot"),
		rec("lesson.gone", expires(3), created(90), front("confidence", "0.5")),
	)
	want := []Flag{
		{ID: "lesson.gone", Reasons: []string{"expired", "never_injected", "no_evidence"}, Recommended: []string{"archive", "keep"}},
		{ID: "lesson.hot", Reasons: []string{"over_injected"}, Recommended: []string{"supersede", "archive"}},
		{ID: "lesson.cool", Reasons: []string{"over_injected"}, Recommended: []string{"supersede", "archive"}},
		{ID: "lesson.unused", Reasons: []string{"never_injected"}, Recommended: []string{"archive"}},
		{ID: "lesson.weak", Reasons: []string{"no_evidence"}, Recommended: []string{"keep"}},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d flags: %+v", len(got), got)
	}
	for i, f := range got {
		if f.ID != want[i].ID || !slices.Equal(f.Reasons, want[i].Reasons) || !slices.Equal(f.Recommended, want[i].Recommended) {
			t.Errorf("flag %d = %+v, want %+v", i, f, want[i])
		}
	}
}

func TestFlagsUsesTheGivenClock(t *testing.T) {
	r := rec("a", func(r *store.Record) { r.Expires = "2026-06-20" })
	later := time.Date(2026, 6, 21, 12, 0, 0, 0, time.Local)
	if got := Flags([]store.Record{r}, &Log{}, Stats{}, later); len(got) != 1 {
		t.Fatalf("flags at the later clock = %+v", got)
	}
	expect(t, "at now", reasons(t, &Log{}, r))
}

func TestQuarantinedRecordsAreNotNeverInjected(t *testing.T) {
	l := &Log{First: daysAgo(90)}
	quarantined := rec("lesson.q", created(90), func(r *store.Record) { r.Sensitivity = "quarantine" })
	expect(t, "quarantined", reasons(t, l, quarantined))
	private := rec("lesson.p", created(90), func(r *store.Record) { r.Sensitivity = "private" })
	expect(t, "private", reasons(t, l, private))
	expect(t, "internal", reasons(t, l, rec("lesson.x", created(90))), "never_injected")
}
