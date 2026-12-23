// `mem ui` integration tests: the real command and server over a synthetic
// home, with the browser opener and the ready signal replaced.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/embed"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type runningUI struct {
	t            *testing.T
	link         string
	base, token  string
	stdout       *lockedBuffer
	stderr       *lockedBuffer
	stdin        *io.PipeWriter
	stop         func()
	exit         chan int
	opened       chan string
	waitExitOnce sync.Once
	code         int
}

// startUI runs `mem --home home ui args...` until the test ends. realSignals
// keeps the production signal handling.
func startUI(t *testing.T, home string, realSignals bool, openErr error, args ...string) *runningUI {
	t.Helper()
	u := &runningUI{t: t, stdout: &lockedBuffer{}, stderr: &lockedBuffer{}, exit: make(chan int, 1), opened: make(chan string, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	prevContext, prevOpen, prevReady := uiContext, uiOpenBrowser, uiReady
	if !realSignals {
		uiContext = func() (context.Context, context.CancelFunc) { return ctx, func() {} }
	}
	uiOpenBrowser = func(link string) error { u.opened <- link; return openErr }
	uiReady = func(link string) { ready <- link }
	in, out := io.Pipe()
	u.stdin, u.stop = out, cancel
	go func() {
		u.exit <- MainWithIO(append([]string{"--home", home, "ui"}, args...), in, u.stdout, u.stderr)
	}()
	t.Cleanup(func() {
		cancel()
		_ = out.Close()
		u.wait()
		uiContext, uiOpenBrowser, uiReady = prevContext, prevOpen, prevReady
	})
	select {
	case u.link = <-ready:
	case code := <-u.exit:
		u.exit <- code
		t.Fatalf("mem ui ended early: %d %s", code, u.stderr)
	case <-time.After(20 * time.Second):
		t.Fatal("mem ui never became ready")
	}
	parsed, err := url.Parse(u.link)
	if err != nil {
		t.Fatal(err)
	}
	u.base = "http://" + parsed.Host
	return u
}

func (u *runningUI) wait() int {
	u.waitExitOnce.Do(func() {
		select {
		case u.code = <-u.exit:
		case <-time.After(20 * time.Second):
			u.t.Error("mem ui did not stop")
		}
	})
	return u.code
}

// login exchanges the code of link for the token.
func (u *runningUI) login(link string) int {
	u.t.Helper()
	_, code, ok := strings.Cut(link, "#code=")
	if !ok {
		u.t.Fatalf("no code in %q", link)
	}
	status, body := u.request("POST", "/api/session", `{"code":"`+code+`"}`)
	if status == 200 {
		u.token, _ = body["token"].(string)
	}
	return status
}

func (u *runningUI) request(method, path, body string) (int, map[string]any) {
	u.t.Helper()
	req, err := http.NewRequest(method, u.base+path, strings.NewReader(body))
	if err != nil {
		u.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+u.token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		u.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		u.t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp.StatusCode, out
}

func (u *runningUI) ok(method, path, body string) map[string]any {
	u.t.Helper()
	status, out := u.request(method, path, body)
	if status != 200 {
		u.t.Fatalf("%s %s: %d %v", method, path, status, out)
	}
	return out
}

func (u *runningUI) recall(prompt, scope string) map[string]any {
	u.t.Helper()
	body, err := json.Marshal(map[string]string{"prompt": prompt, "scope": scope})
	if err != nil {
		u.t.Fatal(err)
	}
	return u.ok("POST", "/api/recall", string(body))
}

func pickedIDs(v any) []string {
	out := []string{}
	for _, item := range v.([]any) {
		out = append(out, item.(map[string]any)["id"].(string))
	}
	return out
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !check(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestUIServeOpenAndNewLink(t *testing.T) {
	home := fixtureHome(t)
	u := startUI(t, home, false, nil)
	if !strings.HasPrefix(u.link, "http://127.0.0.1:") || u.stdout.String() != u.link+"\n" {
		t.Fatalf("stdout = %q, link = %q", u.stdout, u.link)
	}
	// The opener's arguments are visible to other processes: no code in them.
	page := <-u.opened
	if strings.Contains(page, "code=") {
		t.Errorf("the login code is in the opener's arguments: %q", page)
	}
	doc, err := os.ReadFile(page)
	if err != nil || !strings.Contains(string(doc), `content="0;url=`+u.link+`"`) {
		t.Errorf("opener page = %q, %v", doc, err)
	}
	if info, err := os.Stat(page); err == nil && runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("opener page mode = %v", info.Mode())
	}
	t.Cleanup(func() { // runs before startUI's cleanup, so stop first
		u.stop()
		u.wait()
		if _, err := os.Stat(page); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("opener page left behind: %v", err)
		}
	})
	// Enter prints a fresh link, which replaces the first.
	if _, err := io.WriteString(u.stdin, "\n"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a second link", func() bool { return strings.Count(u.stdout.String(), "\n") == 2 })
	second := strings.Split(u.stdout.String(), "\n")[1]
	if second == u.link || !strings.HasPrefix(second, u.base+"/#code=") {
		t.Fatalf("second link = %q", second)
	}
	if status := u.login(u.link); status != 401 {
		t.Errorf("replaced link: %d", status)
	}
	// Nothing but POST /api/session may have used the code.
	if status := u.login(second); status != 200 {
		t.Fatalf("fresh link: %d", status)
	}
	status := u.ok("GET", "/api/status", "")
	if name := status["store"].(map[string]any)["name"]; name != filepath.Base(home) {
		t.Errorf("name = %v", name)
	}

	// Closing stdin (no terminal) leaves the server running.
	if err := u.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	u.ok("GET", "/api/status", "")
	u.stop()
	if code := u.wait(); code != ExitOK {
		t.Fatalf("exit = %d, stderr %s", code, u.stderr)
	}
	if _, err := net.DialTimeout("tcp", strings.TrimPrefix(u.base, "http://"), time.Second); err == nil {
		t.Error("the port is still open")
	}
}

func TestUIFlags(t *testing.T) {
	home := fixtureHome(t)
	u := startUI(t, home, false, nil, "--no-open", "--name", "ส่วนตัว")
	u.login(u.link)
	if name := u.ok("GET", "/api/status", "")["store"].(map[string]any)["name"]; name != "ส่วนตัว" {
		t.Errorf("name = %v", name)
	}
	select {
	case link := <-u.opened:
		t.Errorf("--no-open opened %q", link)
	case <-time.After(100 * time.Millisecond):
	}

	// A taken port is a failure, not a silent move elsewhere.
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(u.base, "http://"))
	code, out, stderr := runHome(t, home, "", "ui", "--no-open", "--port", port)
	mustCode(t, ExitError, code, out, stderr, "taken port")
	if out != "" {
		t.Errorf("printed a link: %q", out)
	}
	for _, argv := range [][]string{{"ui", "--port", "70000"}, {"ui", "--port", "-1"}, {"ui", "extra"}, {"ui", "--host", "0.0.0.0"}} {
		code, out, stderr := runHome(t, home, "", argv...)
		mustCode(t, ExitGuard, code, out, stderr, strings.Join(argv, " "))
	}
	code, out, stderr = runHome(t, filepath.Join(home, "missing"), "", "ui", "--no-open")
	mustCode(t, ExitError, code, out, stderr, "missing home")
}

func TestUIBrowserFailureIsNotFatal(t *testing.T) {
	u := startUI(t, fixtureHome(t), false, errors.New("exit status 3"))
	<-u.opened
	eventually(t, "the browser notice", func() bool { return strings.Contains(u.stderr.String(), "exit status 3") })
	if status := u.login(u.link); status != 200 {
		t.Fatalf("server is down: %d", status)
	}
	u.stop()
	if code := u.wait(); code != ExitOK {
		t.Errorf("exit = %d", code)
	}
}

func TestUIStopsOnSignal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot signal itself on Windows")
	}
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			u := startUI(t, fixtureHome(t), true, nil, "--no-open")
			self, err := os.FindProcess(os.Getpid())
			if err != nil {
				t.Fatal(err)
			}
			if err := self.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if code := u.wait(); code != ExitOK {
				t.Errorf("exit = %d, stderr %s", code, u.stderr)
			}
		})
	}
}

// homeBytes is every file of the home, .memory/, ops/ and .git included.
func homeBytes(t *testing.T, home string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			b.WriteString(p + "\n")
			return err
		}
		data, err := os.ReadFile(p)
		fmt.Fprintf(&b, "%s %x\n", p, data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestUIReadsLeaveTheHomeUntouched(t *testing.T) {
	for _, indexed := range []bool{false, true} {
		t.Run(fmt.Sprintf("indexed=%v", indexed), func(t *testing.T) {
			home := fixtureHome(t)
			// A recall row, so sessions and statistics have something to read.
			code, out, stderr := runHome(t, home, "", "hook", "--event", "user-prompt", "--query", "alpha bravo charlie")
			mustCode(t, ExitOK, code, out, stderr, "hook")
			if indexed {
				code, out, stderr = runHome(t, home, "", "reindex")
				mustCode(t, ExitOK, code, out, stderr, "reindex")
			} else if err := os.RemoveAll(filepath.Join(home, ".memory")); err != nil {
				t.Fatal(err)
			}
			u := startUI(t, home, false, nil, "--no-open")
			u.login(u.link)
			before := homeBytes(t, home)
			paths := []string{"/api/status", "/api/inbox", "/api/inbox?reason=no_evidence", "/api/records",
				"/api/records?status=all&q=alpha+bravo", "/api/sessions"}
			for _, id := range pickedIDs(u.ok("GET", "/api/records?status=all&limit=200", "")["items"]) {
				paths = append(paths, "/api/records/"+id, "/api/records/"+id+"/history")
			}
			for _, path := range paths {
				u.ok("GET", path, "")
			}
			got := u.recall("alpha bravo charlie", "")
			if got["indexed"] != indexed || len(pickedIDs(got["picked"])) == 0 {
				t.Fatalf("recall = %v", got)
			}
			u.recall("alpha bravo charlie", "project:alpha-project")
			if homeBytes(t, home) != before {
				t.Error("reading changed the home")
			}
		})
	}
}

// lastRecallRow reads the newest inject row the hook logged.
func lastRecallRow(t *testing.T, home string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, "ops", "recall-log.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}
	}
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	row := map[string]any{}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &row); err != nil {
		t.Fatal(err)
	}
	return row
}

// assertSameAsHook asks the inspector, then runs the hook on the same state,
// and returns what both picked.
func assertSameAsHook(t *testing.T, u *runningUI, home, prompt, project string) []string {
	t.Helper()
	scope, args := "", []string{"hook", "--event", "user-prompt", "--query", prompt}
	if project != "" {
		scope, args = "project:"+project, append(args, "--project", project)
	}
	got := u.recall(prompt, scope)
	before := len(lastRecallRowBytes(t, home))
	code, out, stderr := runHome(t, home, "", args...)
	mustCode(t, ExitOK, code, out, stderr, "hook")

	inspector := pickedIDs(got["picked"])
	hooked := []string{}
	row := lastRecallRow(t, home)
	if len(lastRecallRowBytes(t, home)) > before {
		for _, id := range row["ids"].([]any) {
			hooked = append(hooked, id.(string))
		}
	}
	if !slices.Equal(inspector, hooked) {
		t.Errorf("%q scope %q: inspector %v, hook %v", prompt, scope, inspector, hooked)
	}
	if len(hooked) > 0 {
		if row["chars"].(float64) != got["used_chars"].(float64) || !strings.Contains(out, got["rendered_text"].(string)) {
			t.Errorf("%q: used_chars %v vs %v; hook output %q, rendered_text %q", prompt, got["used_chars"], row["chars"], out, got["rendered_text"])
		}
	}
	return hooked
}

func lastRecallRowBytes(t *testing.T, home string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, "ops", "recall-log.jsonl"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return data
}

func TestUIRecallPicksWhatTheHookPicks(t *testing.T) {
	home := fixtureHome(t)
	code, out, stderr := runHome(t, home, "", "reindex")
	mustCode(t, ExitOK, code, out, stderr, "reindex")
	u := startUI(t, home, false, nil, "--no-open")
	u.login(u.link)

	total := 0
	for _, prompt := range []string{
		"alpha bravo charlie", "how do the budgets work", "commit the memory records with git",
		"fix the failing test before sync", "quantum chromodynamics lattice gauge", "ok thanks",
	} {
		for _, project := range []string{"", "alpha-project"} {
			total += len(assertSameAsHook(t, u, home, prompt, project))
		}
	}
	if total < 2 {
		t.Fatalf("only %d picks: the comparison shows nothing", total)
	}
}

// fakeEmbedder is a loopback OpenAI-compatible server.
func fakeEmbedder(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var inputs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		mu.Lock()
		inputs = append(inputs, req.Input...)
		mu.Unlock()
		data := []map[string]any{}
		for i, text := range req.Input {
			data = append(data, map[string]any{"index": i, "embedding": []float32{1, float32(len(text)%7) / 7}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(inputs) }
}

func TestUIRecallEmbeddings(t *testing.T) {
	home := fixtureHome(t)
	embedder, inputs := fakeEmbedder(t)
	for _, argv := range [][]string{
		{"embed", "set", "openai-local", "--base-url", embedder.URL + "/v1", "--model", "fake"},
		{"reindex"},
	} {
		code, out, stderr := runHome(t, home, "", argv...)
		mustCode(t, ExitOK, code, out, stderr, argv[0])
	}
	u := startUI(t, home, false, nil, "--no-open")
	u.login(u.link)
	if got := u.recall("alpha bravo charlie", ""); got["dense"] != "on" {
		t.Fatalf("loopback dense = %v", got["dense"])
	}
	if !slices.Contains(inputs(), "alpha bravo charlie") {
		t.Fatal("the query never reached the embedder")
	}
	assertSameAsHook(t, u, home, "alpha bravo charlie", "")

	// A failing embedder degrades to "off" without writing a log line.
	embedder.Close()
	before := homeBytes(t, home)
	if got := u.recall("alpha bravo charlie", ""); got["dense"] != "off" {
		t.Errorf("dead embedder: dense = %v", got["dense"])
	}
	if homeBytes(t, home) != before {
		t.Error("a dense failure changed the home")
	}

	// A remote embedder cannot be configured, and one that a synced store
	// brings in is contacted by neither the inspector nor the hook.
	code, out, stderr := runHome(t, home, "", "embed", "set", "ollama", "--base-url", "http://embed.example.invalid:11434", "--model", "fake")
	mustCode(t, ExitGuard, code, out, stderr, "embed set remote")
	remote := embed.Config{Provider: embed.ModeOllama, BaseURL: "http://embed.example.invalid:11434", Model: "fake"}
	if err := writeEmbeddingBlock(filepath.Join(home, "schema", "taxonomy.json"), &remote); err != nil {
		t.Fatal(err)
	}
	sent := recordHosts(t)
	code, out, stderr = runHome(t, home, "", "hook", "--event", "user-prompt", "--query", "alpha bravo charlie")
	mustCode(t, ExitOK, code, out, stderr, "hook with a remote embedder")
	if !strings.Contains(out, "[id: ") {
		t.Errorf("the hook recalled nothing without the dense stream: %q", out)
	}
	if got := u.recall("alpha bravo charlie", ""); got["dense"] != "skipped_remote" {
		t.Errorf("remote embedder: dense = %v", got["dense"])
	}
	for _, host := range sent() {
		if !strings.HasPrefix(host, "127.0.0.1:") {
			t.Errorf("the inspector sent a request to %s", host)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// recordHosts lists the hosts of every HTTP request made from here on through
// the default transport, which the embedding client uses.
func recordHosts(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var hosts []string
	real := http.DefaultTransport
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		hosts = append(hosts, r.URL.Host)
		mu.Unlock()
		return real.RoundTrip(r)
	})
	t.Cleanup(func() { http.DefaultTransport = real })
	return func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(hosts) }
}

// An embedding model that does not match the index must leave the hook
// working without the dense stream, not crash it.
func TestHookSurvivesEmbeddingModelMismatch(t *testing.T) {
	home := fixtureHome(t)
	embedder, _ := fakeEmbedder(t)
	for _, argv := range [][]string{
		{"embed", "set", "openai-local", "--base-url", embedder.URL + "/v1", "--model", "fake"},
		{"reindex"},
		{"embed", "set", "openai-local", "--base-url", embedder.URL + "/v1", "--model", "other"},
	} {
		code, out, stderr := runHome(t, home, "", argv...)
		mustCode(t, ExitOK, code, out, stderr, argv[0])
	}
	code, out, stderr := runHome(t, home, "", "hook", "--event", "user-prompt", "--query", "alpha bravo charlie")
	mustCode(t, ExitOK, code, out, stderr, "hook")
	if !strings.Contains(out, "[my-memory recall") {
		t.Errorf("no recall: %q (stderr %q)", out, stderr)
	}
}

func TestInitIgnoresTheRecallLog(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	code, out, stderr := runMain(t, "", "init", home)
	mustCode(t, ExitOK, code, out, stderr, "init")
	u := startUI(t, home, false, nil, "--no-open")
	u.login(u.link)
	status := u.ok("GET", "/api/status", "")
	if status["log_ignored"] != true {
		t.Errorf("a fresh home would commit the recall log: %v", status)
	}
}
