package recall

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var now = time.Date(2026, 6, 15, 12, 0, 0, 0, time.Local)

func daysAgo(n int) time.Time { return now.AddDate(0, 0, -n) }

func inject(at time.Time, event, agent, scope string, ids ...string) string {
	if ids == nil {
		ids = []string{}
	}
	data, err := json.Marshal(map[string]any{
		"t": at.Format(time.RFC3339), "type": "inject", "event": event,
		"agent": agent, "scope": scope, "ids": ids,
	})
	if err != nil {
		panic(err)
	}
	return string(data)
}

func logPath(root string) string { return filepath.Join(root, "ops", "recall-log.jsonl") }

func appendLog(t *testing.T, root string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(logPath(root)), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(logPath(root), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		if _, err := f.WriteString(l + "\n"); err != nil {
			t.Fatal(err)
		}
	}
}

func load(t *testing.T, root string) *Log {
	t.Helper()
	l, err := Load(root)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return l
}

func logOf(t *testing.T, lines ...string) *Log {
	t.Helper()
	root := t.TempDir()
	appendLog(t, root, lines...)
	return load(t, root)
}

func TestLoadMissingAndEmptyLog(t *testing.T) {
	root := t.TempDir()
	for _, stage := range []string{"missing", "empty"} {
		if stage == "empty" {
			appendLog(t, root)
		}
		l := load(t, root)
		if len(l.Entries) != 0 || l.Malformed != 0 || !l.First.IsZero() {
			t.Fatalf("%s log: %+v", stage, l)
		}
		st := l.Stats(now, 30)
		if st.Recalls != 0 || st.ScopedShare != 0 || len(st.Records) != 0 || st.WindowDays != 30 {
			t.Fatalf("%s log stats: %+v", stage, st)
		}
		if got := l.Sessions(10); len(got) != 0 {
			t.Fatalf("%s log sessions: %v", stage, got)
		}
		if stage == "missing" {
			if _, err := os.Stat(filepath.Join(root, "ops")); !os.IsNotExist(err) {
				t.Fatalf("Load created ops/ (stat err %v)", err)
			}
		}
	}
}

func TestLoadUnreadableLogIsAnError(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(logPath(root), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Load(root)
	if err == nil {
		t.Fatal("Load of a directory: want an error")
	}
	if strings.Contains(err.Error(), root) {
		t.Fatalf("error leaks the home path: %v", err)
	}
}

func TestLoadCountsMalformedLines(t *testing.T) {
	ts := now.Format(time.RFC3339)
	bad := []string{
		`not json`,
		`{"t":"` + ts + `","type":"inject"`, // truncated
		`[1,2]`,
		`"text"`,
		`null`,
		`{}`,
		`{"t":"` + ts + `","type":7}`,
		`{"type":"inject","ids":["a"]}`,
		`{"t":12,"type":"inject"}`,
		`{"t":"yesterday","type":"inject"}`,
		`{"t":"` + ts + `","type":"inject","ids":"a"}`,
		`{"t":"` + ts + `","type":"inject","ids":["a",5]}`,
		`{"t":"` + ts + `","type":"inject","event":["x"]}`,
		`{"t":"` + ts + `","type":"inject","agent":{}}`,
		`{"t":"` + ts + `","type":"inject","scope":1}`,
		`{"t":"` + ts + `","type":"inject","prompt_head":true}`,
		`{"t":"` + ts + `","type":"inject","scores":["1"]}`,
		`{"t":"` + ts + `","type":"inject","scores":2}`,
		strings.Repeat("x", maxLine+10),
	}
	lines := append([]string{}, bad...)
	lines = append(lines,
		"", "   ",
		`{"t":"`+ts+`","type":"cite","id":"a"}`,
		`{"t":"`+ts+`","type":"session_end"}`,
		`{"t":"`+ts+`","type":"inject","event":"user-prompt","ids":null,"prompt_head":"`+strings.Repeat("p", 200_000)+`"}`,
		inject(now, "user-prompt", "claude", "-", "lesson.1"),
	)
	l := logOf(t, lines...)
	if l.Malformed != len(bad) {
		t.Errorf("Malformed = %d, want %d", l.Malformed, len(bad))
	}
	if len(l.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(l.Entries))
	}
	if len(l.Entries[0].Prompt) != 200_000 || !slices.Equal(l.Entries[1].IDs, []string{"lesson.1"}) {
		t.Errorf("good rows after bad ones were not read intact")
	}
}

func TestLoadParsesRowFieldsAndTimeForms(t *testing.T) {
	l := logOf(t,
		`{"t":"2026-06-01T08:30:00","type":"inject","event":"user-prompt","agent":"claude","scope":"project:x","prompt_head":"hi","ids":["a","b"],"scores":[7.5,6]}`,
		`{"t":"2026-06-02T08:30:00.123456","type":"inject"}`,
		`{"t":"2026-06-03T08:30:00+07:00","type":"inject"}`,
		`{"t":"2026-06-04T08:30:00+0700","type":"inject"}`,
		`{"t":"2026-05-30T08:30:00Z","type":"inject"}`,
	)
	if l.Malformed != 0 || len(l.Entries) != 5 {
		t.Fatalf("malformed %d, entries %d", l.Malformed, len(l.Entries))
	}
	e := l.Entries[0]
	if !e.Time.Equal(time.Date(2026, 6, 1, 8, 30, 0, 0, time.Local)) {
		t.Errorf("zone-less time = %v, want local", e.Time)
	}
	if e.Event != "user-prompt" || e.Agent != "claude" || e.Scope != "project:x" || e.Prompt != "hi" ||
		!slices.Equal(e.IDs, []string{"a", "b"}) || !slices.Equal(e.Scores, []float64{7.5, 6}) {
		t.Errorf("entry = %+v", e)
	}
	offset := time.Date(2026, 6, 4, 8, 30, 0, 0, time.FixedZone("", 7*3600))
	if !l.Entries[3].Time.Equal(offset) {
		t.Errorf("colon-less offset = %v, want %v", l.Entries[3].Time, offset)
	}
	if want := time.Date(2026, 5, 30, 8, 30, 0, 0, time.UTC); !l.First.Equal(want) {
		t.Errorf("First = %v, want the earliest row %v", l.First, want)
	}
}

func TestLoadCacheFollowsSizeAndMtime(t *testing.T) {
	root := t.TempDir()
	appendLog(t, root, inject(now, "user-prompt", "a", "-", "lesson.1"))
	if n := len(load(t, root).Entries); n != 1 {
		t.Fatalf("entries = %d", n)
	}
	appendLog(t, root, inject(now, "user-prompt", "a", "-", "lesson.2"))
	if n := len(load(t, root).Entries); n != 2 {
		t.Fatalf("after append: entries = %d, want 2", n)
	}

	info, err := os.Stat(logPath(root))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(logPath(root))
	if err != nil {
		t.Fatal(err)
	}
	// Same size, same mtime: the cached parse is served (the file is read once).
	swapped := []byte(strings.ReplaceAll(string(data), "lesson.1", "lesson.9"))
	rewrite := func(mtime time.Time) {
		if err := os.WriteFile(logPath(root), swapped, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(logPath(root), mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	rewrite(info.ModTime())
	if got := load(t, root).Entries[0].IDs[0]; got != "lesson.1" {
		t.Fatalf("unchanged (size, mtime): got %s, want the cached lesson.1", got)
	}
	rewrite(info.ModTime().Add(2 * time.Second))
	if got := load(t, root).Entries[0].IDs[0]; got != "lesson.9" {
		t.Fatalf("new mtime: got %s, want lesson.9", got)
	}

	if err := os.Remove(logPath(root)); err != nil {
		t.Fatal(err)
	}
	if n := len(load(t, root).Entries); n != 0 {
		t.Fatalf("after removal: entries = %d", n)
	}
}

func TestReturnedDataDoesNotAliasTheCache(t *testing.T) {
	root := t.TempDir()
	appendLog(t, root, `{"t":"2026-06-01T08:00:00","type":"inject","event":"user-prompt","ids":["a","b"],"scores":[1,2]}`)
	spoil := func(entries []Entry) {
		entries[0].IDs[0], entries[0].Scores[0], entries[0].Event = "spoiled", -1, "spoiled"
		_ = append(entries[0].IDs, "extra")
	}
	check := func(name string, e Entry) {
		t.Helper()
		if e.IDs[0] != "a" || e.Scores[0] != 1 || e.Event != "user-prompt" {
			t.Errorf("%s: modified through a returned value: %+v", name, e)
		}
	}
	spoil(load(t, root).Entries) // the parse that fills the cache
	hit := load(t, root)
	check("after spoiling the first load", hit.Entries[0])
	spoil(hit.Sessions(0))
	check("log after spoiling its sessions", hit.Entries[0])
	spoil(hit.Entries)
	check("after spoiling a cache hit", load(t, root).Entries[0])
}

func TestConcurrentLoad(t *testing.T) {
	root := t.TempDir()
	appendLog(t, root, inject(now, "user-prompt", "a", "-", "lesson.0"))
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				l, err := Load(root)
				if err != nil {
					t.Error(err)
					return
				}
				l.Entries[0].IDs[0] = "scribble"
				l.Stats(now, 30)
				l.Sessions(3)
			}
		}()
		if g%2 == 0 {
			appendLog(t, root, inject(now, "user-prompt", "a", "-", fmt.Sprintf("lesson.%d", g+1)))
		}
	}
	wg.Wait()
	l := load(t, root)
	if len(l.Entries) != 5 || l.Entries[0].IDs[0] != "lesson.0" {
		t.Fatalf("entries = %d, first id %s", len(l.Entries), l.Entries[0].IDs[0])
	}
}

func TestStats(t *testing.T) {
	l := logOf(t,
		inject(daysAgo(40), "user-prompt", "claude", "-", "lesson.old", "lesson.a"),
		inject(daysAgo(30), "user-prompt", "claude", "project:x", "lesson.a", "lesson.a", ""),
		inject(daysAgo(2), "user-prompt", "gemini", "", "lesson.a", "lesson.b"),
		inject(daysAgo(1), "user-prompt", "claude", "-", "lesson.b"),
		inject(daysAgo(1), "user-prompt", "claude", "-"),
		inject(now, "session-start", "claude", "project:x", "lesson.a", "rule.r"),
	)
	st := l.Stats(now, 30)
	if st.Recalls != 4 || st.WindowDays != 30 || st.ScopedShare != 0.25 {
		t.Fatalf("recalls %d window %d scoped %v, want 4 30 0.25", st.Recalls, st.WindowDays, st.ScopedShare)
	}
	a := st.Records["lesson.a"]
	if a.Injections != 2 || a.Share != 0.5 || a.ByAgent["claude"] != 1 || a.ByAgent["gemini"] != 1 || !a.LastInjected.Equal(now) {
		t.Errorf("lesson.a = %+v", a)
	}
	old := st.Records["lesson.old"]
	if old.Injections != 0 || old.Share != 0 || !old.LastInjected.Equal(daysAgo(40)) {
		t.Errorf("lesson.old (outside window) = %+v", old)
	}
	if r := st.Records["rule.r"]; r.Injections != 0 || !r.LastInjected.Equal(now) {
		t.Errorf("rule.r (session-start only) = %+v", r)
	}
	if _, ok := st.Records[""]; ok {
		t.Error("empty id got a stats entry")
	}
	if d := l.Stats(now, 0); d.WindowDays != 30 || d.Recalls != 4 {
		t.Errorf("days=0: window %d recalls %d, want the 30-day default", d.WindowDays, d.Recalls)
	}
}

func TestSessionsNewestFirst(t *testing.T) {
	l := logOf(t,
		inject(daysAgo(1), "user-prompt", "a", "-", "second"),
		inject(daysAgo(3), "user-prompt", "a", "-", "oldest"),
		inject(now, "session-start", "a", "-", "tie-earlier"),
		inject(now, "user-prompt", "a", "-", "tie-later"),
	)
	ids := func(es []Entry) (out []string) {
		for _, e := range es {
			out = append(out, e.IDs[0])
		}
		return out
	}
	if got, want := ids(l.Sessions(0)), []string{"tie-later", "tie-earlier", "second", "oldest"}; !slices.Equal(got, want) {
		t.Errorf("Sessions(0) = %v, want %v", got, want)
	}
	if got, want := ids(l.Sessions(2)), []string{"tie-later", "tie-earlier"}; !slices.Equal(got, want) {
		t.Errorf("Sessions(2) = %v, want %v", got, want)
	}
	if l.Entries[0].IDs[0] != "second" {
		t.Error("Sessions reordered the log itself")
	}
}
