// Behaviour of the API: request decoding, routing, static files, read-only
// GETs, actions, undo and concurrency.
package ui

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
	"github.com/atomsbaza/my-memory-engine/internal/hook"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

func TestStaticFiles(t *testing.T) {
	s := start(t, testHome(t))
	for path, contentType := range map[string]string{
		"/":            "text/html; charset=utf-8",
		"/index.html":  "text/html; charset=utf-8",
		"/app.css":     "text/css; charset=utf-8",
		"/js/main.js":  "text/javascript; charset=utf-8",
		"/favicon.svg": "image/svg+xml",
	} {
		r := s.raw("GET", path, "", nil)
		if r.status != 200 || r.header.Get("Content-Type") != contentType || len(r.body) == 0 {
			t.Errorf("%s: %d %q %d bytes", path, r.status, r.header.Get("Content-Type"), len(r.body))
		}
	}
	for _, path := range []string{"/js", "/js/", "/server.go", "/web/index.html", "/.gitignore", "/lessons/suite.md", "/%2e%2e%2fserver.go"} {
		if r := s.raw("GET", path, "", nil); r.status != 404 {
			t.Errorf("%s: %d, want 404", path, r.status)
		}
	}
	if r := s.raw("POST", "/", "", nil); r.status != http.StatusMethodNotAllowed {
		t.Errorf("POST /: %d, want 405", r.status)
	}
}

func TestRoutingAndDecoding(t *testing.T) {
	home := testHome(t)
	s := start(t, home)
	// A refused curation still takes the store lock, which creates its file.
	s.call("POST", "/api/records/lesson.ffffffff/action", `{"action":"keep"}`)
	before := snapshotTree(t, home)

	for _, path := range []string{"/api/", "/api/nothing", "/api/records/" + idBusy + "/nothing", "/api/sync"} {
		if r := s.call("GET", path, ""); r.status != 404 || r.code(t) != "not_found" {
			t.Errorf("GET %s: %d %s", path, r.status, r.body)
		}
	}
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/status"}, {"DELETE", "/api/records/" + idBusy}, {"GET", "/api/undo"}, {"GET", "/api/recall"},
		{"GET", "/api/records/" + idBusy + "/action"}, {"GET", "/api/records/" + idBusy + "/reveal"}, {"GET", "/api/session"},
		{"HEAD", "/api/status"},
	} {
		if r := s.call(c.method, c.path, ""); r.status != http.StatusMethodNotAllowed || r.header.Get("Allow") == "" {
			t.Errorf("%s %s: %d, want 405", c.method, c.path, r.status)
		}
	}

	action := "/api/records/" + idBusy + "/action"
	for name, body := range map[string]string{
		"unknown field": `{"action":"keep","extra":1}`,
		"trailing data": `{"action":"keep"} {}`,
		"trailing junk": `{"action":"keep"}x`,
		"not an object": `["keep"]`,
		"null":          `null`,
		"empty":         ``,
		"wrong type":    `{"action":1}`,
		"no action":     `{}`,
		"bad action":    `{"action":"delete"}`,
		"stray scope":   `{"action":"keep","scope":"global"}`,
		"stray with":    `{"action":"cite","with":"x"}`,
		"no scope":      `{"action":"scope"}`,
		"no with":       `{"action":"supersede"}`,
		"invalid scope": `{"action":"scope","scope":"everywhere"}`,
		"same scope":    `{"action":"scope","scope":"global"}`,
		"self":          `{"action":"supersede","with":"` + idBusy + `"}`,
	} {
		h := map[string]string{"Authorization": "Bearer " + s.token, "Content-Type": "application/json"}
		if r := s.raw("POST", action, body, h); r.status != 400 || r.code(t) != "bad_request" {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	for _, contentType := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
		h := map[string]string{"Authorization": "Bearer " + s.token, "Content-Type": contentType}
		if r := s.raw("POST", action, `{"action":"keep"}`, h); r.status != 400 {
			t.Errorf("content type %q: %d, want 400", contentType, r.status)
		}
	}
	if r := s.call("POST", "/api/undo", `{}`); r.status != 400 {
		t.Errorf("undo with a body: %d", r.status)
	}
	if r := s.call("POST", "/api/records/lesson.ffffffff/action", `{"action":"keep"}`); r.status != 404 {
		t.Errorf("unknown id: %d %s", r.status, r.body)
	}
	if r := s.call("GET", "/api/records/..%2F..%2Fschema", ""); r.status != 404 {
		t.Errorf("traversal id: %d", r.status)
	}
	for _, path := range []string{"/api/inbox?reason=x", "/api/records?flag=x", "/api/records?limit=-1", "/api/records?offset=a", "/api/sessions?limit=x"} {
		if r := s.call("GET", path, ""); r.status != 400 {
			t.Errorf("%s: %d, want 400", path, r.status)
		}
	}
	if after := snapshotTree(t, home); after != before {
		t.Error("a refused request changed the home")
	}
}

func TestGETsWriteNothing(t *testing.T) {
	home := testHome(t)
	// Stale stat data makes a plain `git status` rewrite its index.
	touched := filepath.Join(home, "lessons", "weak.md")
	data := readFile(t, home, "lessons/weak.md")
	if err := os.Remove(touched); err != nil {
		t.Fatal(err)
	}
	put(t, home, "lessons/weak.md", data)

	s := start(t, home)
	walk := func() {
		for _, path := range []string{
			"/api/status", "/api/inbox", "/api/inbox?reason=no_evidence", "/api/records", "/api/records?q=commit+test",
			"/api/records/" + idBusy, "/api/records/" + idBusy + "/history", "/api/sessions",
		} {
			s.ok("GET", path, "")
		}
		s.ok("POST", "/api/recall", `{"prompt":"run the test suite before commit"}`)
	}
	before := snapshotTree(t, home)
	walk()
	if after := snapshotTree(t, home); after != before {
		t.Error("reading a home without an index changed it")
	}
	if err := domain.ReindexRoot(home); err != nil {
		t.Fatal(err)
	}
	before = snapshotTree(t, home)
	walk()
	if after := snapshotTree(t, home); after != before {
		t.Error("reading an indexed home changed it")
	}
}

func TestInboxAndRecordFilters(t *testing.T) {
	s := start(t, testHome(t))
	ids := func(v any) string {
		var out []string
		for _, item := range v.([]any) {
			out = append(out, item.(map[string]any)["id"].(string))
		}
		return strings.Join(out, " ")
	}

	inbox := s.ok("GET", "/api/inbox", "")
	if got := ids(inbox["items"]); got != idExpired+" "+idBusy {
		t.Errorf("default queue = %q", got)
	}
	by := inbox["by_reason"].(map[string]any)
	if inbox["total"].(float64) != 2 || by["no_evidence"].(float64) < 1 {
		t.Errorf("total = %v, by_reason = %v", inbox["total"], by)
	}
	if got := ids(s.ok("GET", "/api/inbox?reason=no_evidence", "")["items"]); !strings.Contains(got, idWeak) {
		t.Errorf("no_evidence filter = %q", got)
	}
	status := s.ok("GET", "/api/status", "")
	if status["counts"].(map[string]any)["inbox"].(float64) != 2 || status["malformed_log_lines"].(float64) != 1 {
		t.Errorf("status = %v", status)
	}
	store := status["store"].(map[string]any)
	if store["ahead"].(float64) != 1 || store["has_remote"] != true || store["dirty"].(float64) != 0 || store["git_busy"] != false {
		t.Errorf("store = %v", store)
	}

	all := s.ok("GET", "/api/records", "")
	total := all["total"].(float64)
	if total != 9 || s.ok("GET", "/api/records?status=all", "")["total"].(float64) != 10 {
		t.Errorf("total = %v", total)
	}
	// Facets count the whole store whatever the filter is.
	filtered := s.ok("GET", "/api/records?layer=handoff&scope=project:demo-shop&source=agent:gemini&flag=expired", "")
	if ids(filtered["items"]) != idExpired || filtered["facets"].(map[string]any)["status"].(map[string]any)["superseded"].(float64) != 1 {
		t.Errorf("filtered = %v", filtered)
	}
	page := s.ok("GET", "/api/records?limit=2&offset=1", "")
	if len(page["items"].([]any)) != 2 || page["total"].(float64) != total {
		t.Errorf("page = %v", page)
	}
	if got := s.ok("GET", "/api/records?offset=1000&limit=1000000", ""); len(got["items"].([]any)) != 0 {
		t.Errorf("past the end = %v", got["items"])
	}
	if got := ids(s.ok("GET", "/api/records?q=auth+middleware", "")["items"]); !strings.HasPrefix(got, idExpired) {
		t.Errorf("search = %q", got)
	}
	if got := ids(s.ok("GET", "/api/records?q=0a1b2c", "")["items"]); !strings.HasPrefix(got, idBusy) {
		t.Errorf("search by part of an id = %q", got)
	}
	// A layer name is a word, not an id: it must not list every record of it.
	// Only a hidden record id holds "knowledge".
	if got := s.ok("GET", "/api/records?q=knowledge", "")["total"].(float64); got != 0 {
		t.Errorf("search \"knowledge\" matched %v records by id", got)
	}
}

func TestActionsAndUndo(t *testing.T) {
	home := testHome(t)
	s := start(t, home)

	if r := s.call("POST", "/api/undo", ""); r.status != 409 || r.code(t) != "conflict" {
		t.Fatalf("empty undo: %d %s", r.status, r.body)
	}
	original := readFile(t, home, "handoffs/auth.md")
	got := s.action(idExpired, `{"action":"archive"}`)
	change := got["change"].(map[string]any)
	if change["committed"] != true || change["reason"] != "" || got["handled"].(float64) != 1 || got["can_undo"] != true || got["leaves_inbox"] != true {
		t.Fatalf("archive = %v", got)
	}
	if r := s.call("GET", "/api/records/"+idExpired, ""); r.status != 404 {
		t.Errorf("archived record still listed: %d", r.status)
	}
	undo := s.ok("POST", "/api/undo", "")
	if undo["handled"].(float64) != 0 || undo["can_undo"] != false || undo["undone"].(map[string]any)["action"] != "archive" {
		t.Fatalf("undo = %v", undo)
	}
	if readFile(t, home, "handoffs/auth.md") != original {
		t.Error("undo did not restore the file")
	}

	if got := s.action(idExpired, `{"action":"keep"}`); got["leaves_inbox"] != true {
		t.Errorf("keep = %v", got)
	}
	if got := s.ok("GET", "/api/inbox", ""); got["total"].(float64) != 1 {
		t.Errorf("kept record still queued: %v", got["items"])
	}
	if got := s.action(idWeak, `{"action":"scope","scope":"project:demo"}`); got["leaves_inbox"] != false {
		t.Errorf("scope = %v", got)
	}
	s.action(idWeak, `{"action":"supersede","with":"`+idNearMiss+`"}`)
	detail := s.ok("GET", "/api/records/"+idWeak, "")
	if by, _ := detail["superseded_by"].(map[string]any); by == nil || by["id"] != idNearMiss {
		t.Errorf("superseded_by = %v", detail["superseded_by"])
	}
	if r := s.call("POST", "/api/records/"+idWeak+"/action", `{"action":"cite"}`); r.status != 400 {
		t.Errorf("acting on a superseded record: %d %s", r.status, r.body)
	}
}

func TestUndoChangedDropsOnlyThatEntry(t *testing.T) {
	home := testHome(t)
	s := start(t, home)
	s.action(idExpired, `{"action":"keep"}`)
	s.action(idBusy, `{"action":"cite"}`)
	put(t, home, "lessons/suite.md", readFile(t, home, "lessons/suite.md")+"edited by hand\n")

	if r := s.call("POST", "/api/undo", ""); r.status != 409 || r.code(t) != "changed" {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if got := s.ok("POST", "/api/undo", ""); got["undone"].(map[string]any)["id"] != idExpired || got["can_undo"] != false {
		t.Errorf("the older entry = %v", got)
	}
}

func TestGitBusyRefusesAndKeepsUndo(t *testing.T) {
	home := testHome(t)
	s := start(t, home)
	s.action(idExpired, `{"action":"keep"}`)
	put(t, home, ".git/MERGE_HEAD", strings.TrimSpace(git(t, home, "rev-parse", "HEAD"))+"\n")

	for _, r := range []response{
		s.call("POST", "/api/records/"+idBusy+"/action", `{"action":"cite"}`),
		s.call("POST", "/api/undo", ""),
	} {
		if r.status != 409 || r.code(t) != "git_busy" {
			t.Fatalf("%d %s", r.status, r.body)
		}
	}
	status := s.ok("GET", "/api/status", "")
	if status["store"].(map[string]any)["git_busy"] != true || status["can_undo"] != true || status["handled"].(float64) != 1 {
		t.Errorf("status = %v", status)
	}
}

func TestUndoKeepsTheLast20(t *testing.T) {
	s := start(t, testHome(t))
	for range undoDepth + 1 {
		s.action(idBusy, `{"action":"cite"}`)
	}
	for range undoDepth {
		s.ok("POST", "/api/undo", "")
	}
	if r := s.call("POST", "/api/undo", ""); r.status != 409 {
		t.Errorf("21st undo: %d", r.status)
	}
	if got := s.ok("GET", "/api/status", "")["handled"].(float64); got != 1 {
		t.Errorf("handled = %v", got)
	}
}

func TestConcurrentActions(t *testing.T) {
	home := testHome(t)
	s := start(t, home)
	var wg sync.WaitGroup
	const each = 6
	for _, id := range []string{idBusy, idWeak, idNearMiss} {
		for range each {
			wg.Add(2)
			go func() {
				defer wg.Done()
				if r := s.call("POST", "/api/records/"+id+"/action", `{"action":"cite"}`); r.status != 200 {
					t.Errorf("cite %s: %d %s", id, r.status, r.body)
				}
			}()
			go func() {
				defer wg.Done()
				for _, path := range []string{"/api/status", "/api/records/" + id, "/api/inbox"} {
					if r := s.call("GET", path, ""); r.status != 200 {
						t.Errorf("%s: %d %s", path, r.status, r.body)
					}
				}
				if _, err := s.NewLink(); err != nil {
					t.Error(err)
				}
			}()
		}
	}
	wg.Wait()
	for _, c := range []struct{ id, want string }{{idBusy, "uses: 9"}, {idWeak, "uses: 6"}, {idNearMiss, "uses: 6"}} {
		rel := map[string]string{idBusy: "lessons/suite.md", idWeak: "lessons/weak.md", idNearMiss: "decisions/near.md"}[c.id]
		if !strings.Contains(readFile(t, home, rel), c.want+"\n") {
			t.Errorf("%s lost an update:\n%s", c.id, readFile(t, home, rel))
		}
	}
	// Undo and new writes race for the same stack.
	for range each {
		wg.Add(2)
		go func() { defer wg.Done(); s.call("POST", "/api/undo", "") }()
		go func() { defer wg.Done(); s.call("POST", "/api/records/"+idBusy+"/action", `{"action":"keep"}`) }()
	}
	wg.Wait()
	if got := s.ok("GET", "/api/status", "")["handled"].(float64); got != 3*each {
		t.Errorf("handled = %v, want %d", got, 3*each)
	}
}

func TestRecallInspector(t *testing.T) {
	s := start(t, testHome(t))
	short := s.ok("POST", "/api/recall", `{"prompt":"commit"}`)
	if short["too_short"] != true || len(short["picked"].([]any)) != 0 || short["used_chars"].(float64) != 0 {
		t.Errorf("short = %v", short)
	}
	got := s.ok("POST", "/api/recall", `{"prompt":"run the test suite before commit","scope":""}`)
	picked := got["picked"].([]any)
	if len(picked) == 0 || got["too_short"] != false || got["budget_chars"].(float64) != 1400 || got["limit"].(float64) != 5 {
		t.Fatalf("recall = %v", got)
	}
	first := picked[0].(map[string]any)
	sum := 0.0
	for _, p := range first["parts"].([]any) {
		sum += p.(map[string]any)["value"].(float64)
	}
	if first["id"] != idBusy || first["rendered"] != "full" || sum*first["decay"].(float64) != first["score"].(float64) {
		t.Errorf("picked[0] = %v (sum %v)", first, sum)
	}
	text := got["rendered_text"].(string)
	if got["used_chars"].(float64) != float64(len([]rune(text))) || !strings.Contains(text, "[id: "+idBusy+"]") {
		t.Errorf("rendered_text = %q, used_chars = %v", text, got["used_chars"])
	}
	// Words past the cap do not count.
	long := s.ok("POST", "/api/recall", `{"prompt":"`+strings.Repeat("x", hook.PromptCap)+` run the test suite before commit"}`)
	if long["too_short"] != true {
		t.Errorf("prompt was not capped: %v", long)
	}
}

func TestRenderRecallStates(t *testing.T) {
	long := strings.Repeat("word ", 100) // clipped to 340 runes a line
	var recs []recordInput
	for i := range 5 {
		recs = append(recs, recordInput{id: "lesson.0000000" + string(rune('1'+i)), body: long})
	}
	records := toRecords(recs)
	text, used, rendered := renderRecall(records)
	block := domain.RenderRecallBody(records, 1400)
	if text != block || used != len([]rune(block)) {
		t.Errorf("text is not the hook's block")
	}
	if got := strings.Join(rendered, " "); got != "full full full partial none" {
		t.Errorf("rendered = %s", got)
	}

	records[1].Sensitivity = "private"
	records[1].Body = strings.Repeat("zebrafish ", 60)
	records[3].Sensitivity = "private"
	records[3].Body = strings.Repeat("quokka ", 60)
	text, _, _ = renderRecall(records)
	lines := strings.Split(text, "\n")
	if strings.Contains(text, "zebrafish") || strings.Contains(text, "quokka") || len(lines) != 4 || !strings.HasSuffix(text, " …") {
		t.Errorf("private lines: %q", text)
	}
	if want := strings.Split(domain.RenderRecallBody(records, 1400), "\n"); lines[0] != want[0] || lines[2] != want[2] {
		t.Errorf("public lines changed: %q", text)
	}
}

type recordInput struct{ id, body string }

func toRecords(in []recordInput) []store.Record {
	out := make([]store.Record, len(in))
	for i, r := range in {
		out[i] = store.Record{ID: r.id, Body: r.body, Sensitivity: "internal"}
	}
	return out
}

func TestNestedHomeHasNoGit(t *testing.T) {
	parent := t.TempDir()
	git(t, parent, "init", "-q")
	home := filepath.Join(parent, "memory")
	if err := os.Rename(testHome(t), home); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(home, ".git")); err != nil {
		t.Fatal(err)
	}
	st := start(t, home).call("GET", "/api/status", "").json(t)["store"].(map[string]any)
	if st["git"] != false {
		t.Errorf("status of a home inside another repository: git = %v, want false", st["git"])
	}
}

func TestRecallReadsAsMuchPromptAsTheHook(t *testing.T) {
	var got string
	s := start(t, testHome(t), func(o *Options) {
		inner := o.Recall
		o.Recall = func(prompt, scope string) (Selection, error) { got = prompt; return inner(prompt, scope) }
	})
	long := strings.Repeat("ก", 1500)
	s.call("POST", "/api/recall", `{"prompt":"`+long+`","scope":""}`)
	fromHook := hook.ExtractPrompt(`{"prompt":"`+long+`"}`, "claude")
	if got != fromHook {
		t.Errorf("inspector reads %d runes, the hook %d", len([]rune(got)), len([]rune(fromHook)))
	}
}
