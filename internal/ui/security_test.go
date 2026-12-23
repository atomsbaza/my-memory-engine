// One test per security rule of the spec (5.1); each fails when its check is
// removed.
package ui

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
	"github.com/atomsbaza/my-memory-engine/internal/priv"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestS1BindsLoopbackOnly(t *testing.T) {
	s := start(t, testHome(t))
	addr, ok := s.Addr().(*net.TCPAddr)
	if !ok || !addr.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("listening on %v, want 127.0.0.1", s.Addr())
	}
}

func TestS2BearerRequired(t *testing.T) {
	s := start(t, testHome(t))
	for name, header := range map[string]map[string]string{
		"none":   {},
		"wrong":  {"Authorization": "Bearer " + strings.Repeat("A", len(s.token))},
		"prefix": {"Authorization": "Bearer " + s.token[:len(s.token)-1]},
		"scheme": {"Authorization": s.token},
		"cookie": {"Cookie": "token=" + s.token},
	} {
		for _, path := range []string{"/api/status", "/api/records/" + idBusy, "/api/nothing"} {
			if r := s.raw("GET", path, "", header); r.status != http.StatusUnauthorized || r.code(t) != "unauthorized" {
				t.Errorf("%s %s: status %d, want 401", name, path, r.status)
			}
		}
	}
	if len(s.token) < 43 { // 32 random bytes in base64
		t.Errorf("token is %d characters", len(s.token))
	}
}

func TestS2CodeIsSingleUseAndExpires(t *testing.T) {
	s := start(t, testHome(t))
	now := time.Now()
	var mu sync.Mutex
	s.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	link := func() string {
		l, err := s.NewLink()
		if err != nil {
			t.Fatal(err)
		}
		prefix := s.base + "/#code="
		if !strings.HasPrefix(l, prefix) {
			t.Fatalf("link %q does not carry the code in the fragment of %s", l, s.base)
		}
		return strings.TrimPrefix(l, prefix)
	}
	exchange := func(code string) response {
		return s.raw("POST", "/api/session", `{"code":"`+code+`"}`, map[string]string{"Content-Type": "application/json"})
	}

	code := link()
	if code == s.token {
		t.Fatal("the link carries the token itself")
	}
	if r := exchange("wrong"); r.status != http.StatusUnauthorized {
		t.Fatalf("wrong code: %d", r.status)
	}
	r := exchange(code) // a wrong guess must not burn the code
	if r.status != http.StatusOK || r.json(t)["token"] != s.token {
		t.Fatalf("exchange: %d %s", r.status, r.body)
	}
	if r := exchange(code); r.status != http.StatusUnauthorized {
		t.Fatalf("second use: %d, want 401", r.status)
	}
	if r := exchange(""); r.status != http.StatusUnauthorized {
		t.Fatalf("empty code after use: %d, want 401", r.status)
	}

	stale := link()
	advance(codeLifetime)
	if r := exchange(stale); r.status != http.StatusUnauthorized {
		t.Fatalf("expired code: %d, want 401", r.status)
	}
	first, second := link(), link()
	advance(codeLifetime - time.Second)
	if r := exchange(first); r.status != http.StatusUnauthorized {
		t.Fatalf("replaced code: %d, want 401", r.status)
	}
	if r := exchange(second); r.status != http.StatusOK {
		t.Fatalf("fresh code within the lifetime: %d", r.status)
	}
}

func TestS3HostAllowList(t *testing.T) {
	s := start(t, testHome(t))
	_, port, _ := net.SplitHostPort(s.Addr().String())
	auth := "Bearer " + s.token
	for _, path := range []string{"/", "/js/main.js", "/api/status"} {
		for _, host := range []string{"127.0.0.1:" + port, "localhost:" + port} {
			if r := s.raw("GET", path, "", map[string]string{"Host": host, "Authorization": auth}); r.status != http.StatusOK {
				t.Errorf("%s Host %s: %d, want 200", path, host, r.status)
			}
		}
		for _, host := range []string{"evil.example:" + port, "127.0.0.1", "localhost:1", "127.0.0.1.evil.example:" + port} {
			if r := s.raw("GET", path, "", map[string]string{"Host": host, "Authorization": auth}); r.status != http.StatusForbidden {
				t.Errorf("%s Host %s: %d, want 403", path, host, r.status)
			}
		}
	}
}

func TestS3OriginAllowList(t *testing.T) {
	s := start(t, testHome(t))
	_, port, _ := net.SplitHostPort(s.Addr().String())
	for _, path := range []string{"/", "/api/status"} {
		for origin, want := range map[string]int{
			"http://127.0.0.1:" + port: 200, "http://localhost:" + port: 200,
			"http://evil.example": 403, "null": 403, "https://127.0.0.1:" + port: 403, "http://127.0.0.1:1": 403,
		} {
			r := s.raw("GET", path, "", map[string]string{"Origin": origin, "Authorization": "Bearer " + s.token})
			if r.status != want {
				t.Errorf("%s Origin %s: %d, want %d", path, origin, r.status, want)
			}
		}
	}
}

func TestS4SecurityHeaders(t *testing.T) {
	s := start(t, testHome(t))
	const csp = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	for name, r := range map[string]response{
		"page":      s.raw("GET", "/", "", nil),
		"api":       s.call("GET", "/api/status", ""),
		"api 401":   s.raw("GET", "/api/status", "", nil),
		"api 404":   s.call("GET", "/api/nothing", ""),
		"forbidden": s.raw("GET", "/api/status", "", map[string]string{"Host": "evil.example"}),
		"static404": s.raw("GET", "/missing", "", nil),
	} {
		for header, want := range map[string]string{
			"Content-Security-Policy": csp, "X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer",
		} {
			if got := r.header.Get(header); got != want {
				t.Errorf("%s: %s = %q, want %q", name, header, got, want)
			}
		}
		if strings.HasPrefix(name, "api") || name == "forbidden" {
			if got := r.header.Get("Cache-Control"); got != "no-store" {
				t.Errorf("%s: Cache-Control = %q, want no-store", name, got)
			}
		}
		if r.header.Get("Set-Cookie") != "" || r.header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: cookie or CORS header set", name)
		}
	}
}

// S5 is the client's rule; this keeps the embedded files to it.
func TestS5ClientNeverParsesRecordText(t *testing.T) {
	unsafe := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\(|new Function|\son[a-z]+\s*=\s*["']|<script>|javascript:`)
	seen := 0
	err := fs.WalkDir(webFiles, "web", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := webFiles.ReadFile(p)
		if err != nil {
			return err
		}
		seen++
		if m := unsafe.Find(data); m != nil {
			t.Errorf("%s uses %q", p, m)
		}
		return nil
	})
	if err != nil || seen < 8 {
		t.Fatalf("walked %d files: %v", seen, err)
	}
}

// assertNoSecret fails when a response holds any word of a hidden record.
func assertNoSecret(t *testing.T, what string, r response) {
	t.Helper()
	for _, word := range secretWords {
		if bytes.Contains(bytes.ToLower(r.body), []byte(word)) {
			t.Errorf("%s shows %q: %s", what, word, r.body)
		}
	}
}

func TestS6HiddenTextNeverLeaves(t *testing.T) {
	home := testHome(t)
	// Commit subjects quote titles, the way `mem add` writes them.
	put(t, home, "lessons/secret.md", readFile(t, home, "lessons/secret.md")+"more\n")
	git(t, home, "commit", "-q", "-am", "lesson(global): zebrafish deploy checklist")
	for _, indexed := range []bool{false, true} {
		if indexed {
			if err := domain.ReindexRoot(home); err != nil {
				t.Fatal(err)
			}
		}
		s := start(t, home)
		paths := []string{"/api/inbox", "/api/records", "/api/records?status=all", "/api/sessions"}
		for _, reason := range reasonNames {
			paths = append(paths, "/api/inbox?reason="+reason)
		}
		for _, id := range []string{idPrivate, idHiddenPriv, idQuarant, idHush} {
			paths = append(paths, "/api/records/"+id, "/api/records/"+id+"/history")
		}
		for _, path := range paths {
			r := s.call("GET", path, "")
			if r.status != http.StatusOK {
				t.Fatalf("%s: %d %s", path, r.status, r.body)
			}
			assertNoSecret(t, path, r)
		}
		history := s.ok("GET", "/api/records/"+idHiddenPriv+"/history", "")
		if len(history["commits"].([]any)) == 0 {
			t.Fatal("no history to check")
		}

		// A search word found only in hidden text matches nothing.
		for _, word := range secretWords {
			got := s.ok("GET", "/api/records?status=all&q="+word, "")
			if got["total"].(float64) != 0 {
				t.Errorf("indexed=%v: search %q matched hidden text: %v", indexed, word, got["items"])
			}
		}
		// The id and the tags stay searchable.
		if got := s.ok("GET", "/api/records?q="+idHiddenPriv, ""); got["total"].(float64) < 1 {
			t.Errorf("indexed=%v: search by id found nothing", indexed)
		}

		detail := s.ok("GET", "/api/records/"+idPrivate, "")
		if detail["body"] != "" || detail["body_hidden"] != true || detail["revealable"] != true || detail["title"] != "" || detail["private"] != true {
			t.Errorf("private detail = %v", detail)
		}
		front := detail["front"].(map[string]any)
		for _, key := range []string{"evidence", "problem", "predicted", "observed", "title"} {
			if _, ok := front[key]; ok {
				t.Errorf("front shows %s", key)
			}
		}

		// The hook picks the private lesson, so the inspector lists it, but
		// shows none of its text and no number derived from that text.
		recall := s.call("POST", "/api/recall", `{"prompt":"zebrafish rollback pangolin checklist deploy"}`)
		rendered := recall.json(t)
		assertNoSecret(t, "recall", recall)
		var found map[string]any
		for _, p := range rendered["picked"].([]any) {
			if p.(map[string]any)["id"] == idHiddenPriv {
				found = p.(map[string]any)
			}
		}
		if found == nil {
			t.Fatalf("indexed=%v: the hook's pick is missing: %v", indexed, rendered["picked"])
		}
		for _, p := range found["parts"].([]any) {
			part := p.(map[string]any)
			if (part["name"] == "title" || part["name"] == "body") && part["value"].(float64) != 0 {
				t.Errorf("part %v reveals a hidden match", part)
			}
		}
		if text := rendered["rendered_text"].(string); !strings.Contains(text, "[id: "+idHiddenPriv+"]") {
			t.Errorf("rendered_text lost the record: %q", text)
		}
		// A near miss may not surface through hidden text either.
		for _, p := range rendered["others"].([]any) {
			if id := p.(map[string]any)["id"]; id == idHush {
				t.Errorf("a record matching only in hidden text is listed: %v", p)
			}
		}
	}
}

func TestS6Reveal(t *testing.T) {
	home := testHome(t)
	recipient, secret, err := priv.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	armored, err := priv.Encrypt("platypus plaintext\n", []string{recipient})
	if err != nil {
		t.Fatal(err)
	}
	const idSealed = "lesson.a9ea9ea9"
	// Sensitivity is internal on purpose: the ciphertext alone makes it private.
	put(t, home, "lessons/sealed.md", record(idSealed, "lesson", "title: platypus title", armored))
	git(t, home, "add", "-A")
	git(t, home, "commit", "-q", "-m", "sealed")
	t.Setenv("MEM_AGE_KEY", "")
	t.Setenv("MEM_AGE_KEY_FILE", "")
	s := start(t, home)

	for _, path := range []string{"/api/records/" + idSealed, "/api/records?status=all", "/api/records/" + idSealed + "/history"} {
		r := s.call("GET", path, "")
		if r.status != 200 || bytes.Contains(r.body, []byte("platypus")) || bytes.Contains(r.body, []byte("AGE ENCRYPTED")) {
			t.Errorf("%s: %d %s", path, r.status, r.body)
		}
	}
	reveal := func() response { return s.call("POST", "/api/records/"+idSealed+"/reveal", "") }
	if r := reveal(); r.status != http.StatusConflict || r.code(t) != "conflict" {
		t.Fatalf("no key: %d %s", r.status, r.body)
	}
	_, other, err := priv.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEM_AGE_KEY", other)
	if r := reveal(); r.status != http.StatusConflict {
		t.Fatalf("wrong key: %d %s", r.status, r.body)
	}
	t.Setenv("MEM_AGE_KEY", secret)
	before := snapshotTree(t, home)
	got := s.ok("POST", "/api/records/"+idSealed+"/reveal", "")
	if got["body"] != "platypus plaintext\n" || got["title"] != "platypus title" {
		t.Fatalf("reveal = %v", got)
	}
	if after := snapshotTree(t, home); after != before {
		t.Error("reveal changed the home")
	}

	// A plaintext private record needs no key; a quarantined one never opens.
	t.Setenv("MEM_AGE_KEY", "")
	if got := s.ok("POST", "/api/records/"+idPrivate+"/reveal", ""); !strings.Contains(got["body"].(string), "pangolin") {
		t.Errorf("reveal plaintext private = %v", got)
	}
	r := s.call("POST", "/api/records/"+idQuarant+"/reveal", "")
	if r.status != http.StatusForbidden {
		t.Errorf("quarantine reveal: %d %s", r.status, r.body)
	}
	assertNoSecret(t, "quarantine reveal", r)
}

func TestS7BodyBoundsAndTimeouts(t *testing.T) {
	s := start(t, testHome(t))
	big := `{"prompt":"` + strings.Repeat("a", maxJSONBody) + `"}`
	for _, path := range []string{"/api/recall", "/api/records/" + idBusy + "/action", "/api/undo", "/api/records/" + idBusy + "/reveal"} {
		if r := s.call("POST", path, big); r.status != http.StatusRequestEntityTooLarge || r.code(t) != "too_large" {
			t.Errorf("%s: %d, want 413", path, r.status)
		}
	}
	h := s.http
	if h.ReadHeaderTimeout <= 0 || h.ReadTimeout <= 0 || h.WriteTimeout <= 0 || h.IdleTimeout <= 0 {
		t.Errorf("server timeouts are not all set: %+v", []time.Duration{h.ReadHeaderTimeout, h.ReadTimeout, h.WriteTimeout, h.IdleTimeout})
	}
}

func TestS9ErrorsAndLogsCarryNoPathOrPrompt(t *testing.T) {
	home := testHome(t)
	s := start(t, home, func(o *Options) {
		o.Recall = func(prompt, _ string) (Selection, error) {
			return Selection{}, errors.New("search " + prompt + " in " + home + ": boom")
		}
	})
	r := s.call("POST", "/api/recall", `{"prompt":"wombat secret prompt"}`)
	if r.status != 500 || r.code(t) != "internal" {
		t.Fatalf("%d %s", r.status, r.body)
	}
	// An unreadable log is an OS error that names the full path.
	logPath := filepath.Join(home, filepath.FromSlash(domain.RecallLogRel))
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(logPath, 0o755); err != nil {
		t.Fatal(err)
	}
	r2 := s.call("GET", "/api/status", "")
	if r2.status != 500 {
		t.Fatalf("%d %s", r2.status, r2.body)
	}
	logged := s.log.String()
	if !strings.Contains(logged, "recall failed") || !strings.Contains(logged, "recall log failed") {
		t.Errorf("failures are not observable: %q", logged)
	}
	for _, leak := range []string{home, filepath.Base(home), "wombat", s.token} {
		if strings.Contains(logged, leak) || bytes.Contains(r.body, []byte(leak)) || bytes.Contains(r2.body, []byte(leak)) {
			t.Errorf("leaked %q: log %q bodies %s %s", leak, logged, r.body, r2.body)
		}
	}
}

func TestS9PanicsAndServerErrorsCarryNoText(t *testing.T) {
	home := testHome(t)
	s := start(t, home, func(o *Options) {
		o.Recall = func(prompt, _ string) (Selection, error) { panic(home + " " + prompt) }
	})
	r := s.call("POST", "/api/recall", `{"prompt":"wombat secret prompt"}`)
	if r.status != 500 || r.code(t) != "internal" {
		t.Fatalf("%d %s", r.status, r.body)
	}
	s.http.ErrorLog.Printf("http: panic serving %s: wombat", home) // what net/http would say
	logged := s.log.String()
	if strings.Count(logged, "details withheld") != 2 {
		t.Errorf("failures are not observable: %q", logged)
	}
	if strings.Contains(logged, "wombat") || strings.Contains(logged, filepath.Base(home)) || bytes.Contains(r.body, []byte("wombat")) {
		t.Errorf("leaked: %q %s", logged, r.body)
	}
}

func TestS9CommitReasonIsSanitised(t *testing.T) {
	home := testHome(t)
	put(t, home, ".git/index.lock", "")
	s := start(t, home)
	r := s.call("POST", "/api/records/"+idBusy+"/action", `{"action":"cite"}`)
	change := r.json(t)["change"].(map[string]any)
	if change["committed"] != false || change["reason"] != "git index ถูกล็อกอยู่" {
		t.Errorf("change = %v", change)
	}
	if bytes.Contains(r.body, []byte(filepath.Base(home))) {
		t.Errorf("path leaked: %s", r.body)
	}
}

func TestS10LogIgnored(t *testing.T) {
	home := testHome(t)
	s := start(t, home)
	if got := s.ok("GET", "/api/status", "")["log_ignored"]; got != true {
		t.Fatalf("log_ignored = %v, want true", got)
	}
	put(t, home, ".gitignore", ".memory/\n")
	if got := s.ok("GET", "/api/status", "")["log_ignored"]; got != false {
		t.Errorf("without the ignore rule: log_ignored = %v, want false", got)
	}
	put(t, home, ".gitignore", ".memory/\n"+domain.RecallLogRel+"\n")
	git(t, home, "add", "-f", domain.RecallLogRel)
	if got := s.ok("GET", "/api/status", "")["log_ignored"]; got != false {
		t.Errorf("tracked log: log_ignored = %v, want false", got)
	}
}

func TestS6UnknownSensitivityIsHidden(t *testing.T) {
	for value, visible := range map[string]bool{
		"public": true, "internal": true, "": true,
		"Private": false, "[private]": false, "private # note": false, "secret": false,
	} {
		home := testHome(t)
		line := "sensitivity: " + value + "\n"
		if value == "" {
			line = ""
		}
		put(t, home, "lessons/odd.md", "---\nid: lesson.0dd00001\ntitle: ODDTITLE\nlayer: lesson\nscope: global\nstatus: active\n"+line+"---\nODDBODY\n")
		r := start(t, home).call("GET", "/api/records/lesson.0dd00001", "")
		if got := strings.Contains(string(r.body), "ODDBODY") && strings.Contains(string(r.body), "ODDTITLE"); got != visible {
			t.Errorf("sensitivity %q: visible = %v, want %v", value, got, visible)
		}
	}
}

func TestNoWriteStartsAfterShutdown(t *testing.T) {
	home := testHome(t)
	s := start(t, home)
	before := snapshotTree(t, home)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = s.Shutdown(ctx)
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"action":"keep"}`))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", idBusy)
	if _, err := s.postAction(httptest.NewRecorder(), req); err == nil {
		t.Error("a write ran after Shutdown")
	}
	if snapshotTree(t, home) != before {
		t.Error("the home changed after Shutdown")
	}
}
