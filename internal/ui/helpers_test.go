// Shared fixtures: a synthetic memory home (git repo with a remote), a running
// server on a real loopback port and a small HTTP client.
package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
	"github.com/atomsbaza/my-memory-engine/internal/index"
	"github.com/atomsbaza/my-memory-engine/internal/schema"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

const (
	idBusy       = "lesson.0a1b2c3d"    // over_injected, supersedes idOld
	idOld        = "lesson.3d4e5f60"    // superseded
	idExpired    = "handoff.1b2c3d4e"   // expired
	idPrivate    = "knowledge.2c3d4e5f" // private knowledge record
	idHiddenPriv = "lesson.5ec8e700"    // private lesson
	idQuarant    = "lesson.0badc0de"    // quarantined
	idWeak       = "lesson.77777777"    // no_evidence only
	idHush       = "decision.00ff00ff"  // private, weak match
	idNearMiss   = "decision.44444444"
	idMissing    = "lesson.4e5f6071"
	busyRecalls  = 60
)

// secretWords appear only in text a hidden record must not show.
var secretWords = []string{"zebrafish", "quokka", "narwhal", "axolotl", "okapi", "pangolin"}

func day(offset int) string { return time.Now().AddDate(0, 0, offset).Format("2006-01-02") }

func record(id, layer, extra, body string) string {
	front := map[string]string{
		"id": id, "layer": layer, "scope": "global", "status": "active", "sensitivity": "internal",
		"source": "agent:claude", "created": day(-90), "last_used": day(-3), "expires": "none",
		"confidence": "1.0", "title": "title of " + id,
	}
	for _, line := range strings.Split(extra, "\n") {
		if key, value, ok := strings.Cut(line, ": "); ok {
			front[key] = value
		}
	}
	var b strings.Builder
	b.WriteString("---\n")
	for _, key := range []string{"id", "title", "layer", "scope", "tags", "confidence", "source", "created", "last_used",
		"expires", "status", "sensitivity", "supersedes", "superseded_by", "uses", "problem", "predicted", "observed", "evidence"} {
		if v, ok := front[key]; ok {
			fmt.Fprintf(&b, "%s: %s\n", key, v)
		}
	}
	b.WriteString("---\n\n" + body + "\n")
	return b.String()
}

func put(t *testing.T, home, rel, content string) {
	t.Helper()
	path := filepath.Join(home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=test", "-c", "user.email=test@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// testHome builds the synthetic home.
func testHome(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	home := t.TempDir()
	put(t, home, ".gitignore", ".memory/\n*.sqlite\n"+domain.RecallLogRel+"\n")
	put(t, home, "lessons/suite.md", record(idBusy, "lesson",
		"title: run the whole test suite before commit\ntags: [testing]\nuses: 3\nsupersedes: "+idOld+"\nevidence: [session s-0914]",
		"**Rule.** run the whole test suite before commit and attach the exit code.\n\n**Evidence.** demo CI went red twice"))
	put(t, home, "lessons/old.md", record(idOld, "lesson",
		"status: superseded\nsuperseded_by: "+idBusy, "run test before commit"))
	put(t, home, "handoffs/auth.md", record(idExpired, "handoff",
		"title: auth middleware handoff stopped at test\nscope: project:demo-shop\nsource: agent:gemini\ntags: [auth]\nexpires: "+day(-10),
		"**Evidence.** none yet. auth middleware move stopped at the test step"))
	put(t, home, "knowledge/private.md", record(idPrivate, "knowledge",
		"title: zebrafish notes\nsensitivity: private\ntags: [testing]\nproblem: quokka problem\npredicted: narwhal\nobserved: axolotl\nevidence: [okapi evidence]",
		"pangolin body about zebrafish"))
	put(t, home, "lessons/secret.md", record(idHiddenPriv, "lesson",
		"title: zebrafish deploy checklist\nsensitivity: private\ntags: [deploy]\nevidence: [okapi evidence]",
		"**Evidence.** pangolin deploy checklist zebrafish rollback"))
	put(t, home, "lessons/quarantine.md", record(idQuarant, "lesson",
		"title: quokka scraped note\nsensitivity: quarantine\nsource: external:web",
		"**Evidence.** narwhal scraped text about deploy rollback"))
	put(t, home, "lessons/weak.md", record(idWeak, "lesson",
		"confidence: 0.5\nlast_used: "+day(-1)+"\ncreated: "+day(-5), "prefer small patches"))
	put(t, home, "decisions/near.md", record(idNearMiss, "decision",
		"created: "+day(-5), "**Evidence.** note: commit messages stay short"))

	put(t, home, "decisions/weak.md", record("decision.55555555", "decision",
		"created: "+day(-5)+"\nconfidence: 0.1", "**Evidence.** suite speed"))

	put(t, home, "decisions/hush.md", record(idHush, "decision",
		"title: okapi ruling\nsensitivity: private\nconfidence: 0.1\ncreated: "+day(-5), "**Evidence.** pangolin"))

	var log strings.Builder
	row := func(at time.Time, prompt, agent string, ids []string, scores []float64) {
		data, err := json.Marshal(map[string]any{"t": at.Format(time.RFC3339), "type": "inject", "event": "user-prompt",
			"agent": agent, "session": "s", "scope": "-", "prompt_head": prompt, "ids": ids, "scores": scores})
		if err != nil {
			t.Fatal(err)
		}
		log.WriteString(string(data) + "\n")
	}
	for i := range busyRecalls {
		agent := []string{"claude", "gemini"}[i%2]
		row(time.Now().Add(-time.Duration(busyRecalls-i)*time.Hour), "update the README then commit", agent, []string{idBusy}, []float64{12.1})
	}
	row(time.Now().Add(-time.Minute), "newest prompt", "claude", []string{idBusy, idMissing, idHiddenPriv}, []float64{12.1, 6.4, 7})
	log.WriteString("not json\n")
	put(t, home, domain.RecallLogRel, log.String())

	remote := t.TempDir()
	git(t, remote, "init", "-q", "--bare")
	git(t, home, "init", "-q")
	git(t, home, "config", "user.name", "test")
	git(t, home, "config", "user.email", "test@example.invalid")
	git(t, home, "add", "-A")
	git(t, home, "commit", "-q", "-m", "cite(global): "+idBusy)
	git(t, home, "remote", "add", "origin", remote)
	git(t, home, "push", "-q", "-u", "origin", "HEAD")
	put(t, home, "lessons/suite.md", strings.Replace(readFile(t, home, "lessons/suite.md"), "uses: 3", "uses: 3\nhalf_life: inf", 1))
	git(t, home, "commit", "-q", "-am", "edit "+idBusy)
	return home
}

func readFile(t *testing.T, home, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// testRecall selects the way the hook does; the real adapter is tested in
// internal/cli, which owns it.
func testRecall(home string) RecallFunc {
	return func(prompt, scope string) (Selection, error) {
		recs, err := store.Scan(home)
		if err != nil {
			return Selection{}, err
		}
		scoring := domain.DefaultScoring
		options := domain.RetrievalOptions{Query: prompt, Scope: scope, Threshold: scoring.ThresholdHook, Limit: 5, Scoring: &scoring}
		closer := func() {}
		if _, serr := os.Stat(index.IndexPath(home)); serr == nil {
			ix, err := index.Open(index.IndexPath(home))
			if err != nil {
				return Selection{}, err
			}
			options.FTS, options.LoadEdges, options.Indexed = ix.Search, ix.Edges, true
			closer = func() { _ = ix.Close() }
		}
		picked, err := domain.PickForQuery(domain.WithoutPrivate(recs), options)
		if err != nil {
			return Selection{}, err
		}
		return Selection{Records: recs, Options: options, Picked: picked, Dense: "off", Close: closer}, nil
	}
}

type testServer struct {
	*Server
	t    *testing.T
	home string
	base string
	log  *syncBuffer
}

func start(t *testing.T, home string, mutate ...func(*Options)) *testServer {
	t.Helper()
	if _, err := schema.LoadSchema(home); err != nil {
		t.Fatal(err)
	}
	logged := &syncBuffer{}
	opt := Options{Root: home, Name: "demo", Version: "0.0.0-test", Recall: testRecall(home), Log: logged}
	for _, m := range mutate {
		m(&opt)
	}
	s, err := Listen(opt, 0)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.Shutdown(ctx); err != nil {
			t.Errorf("shutdown: %v", err)
		}
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return &testServer{Server: s, t: t, home: home, base: "http://" + s.Addr().String(), log: logged}
}

type response struct {
	status int
	header http.Header
	body   []byte
}

func (r response) json(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatalf("not JSON (status %d): %q", r.status, r.body)
	}
	return out
}

func (r response) code(t *testing.T) string {
	t.Helper()
	e, _ := r.json(t)["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

// raw sends a request with exactly the given headers. "Host" sets the Host line.
func (s *testServer) raw(method, path, body string, headers map[string]string) response {
	s.t.Helper()
	req, err := http.NewRequest(method, s.base+path, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	for k, v := range headers {
		if k == "Host" {
			req.Host = v
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Errorf("%s %s: %v", method, path, err)
		return response{}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Errorf("%s %s: %v", method, path, err)
	}
	return response{resp.StatusCode, resp.Header, data}
}

// call is raw with the bearer token and, for a body, the JSON content type.
func (s *testServer) call(method, path, body string) response {
	s.t.Helper()
	h := map[string]string{"Authorization": "Bearer " + s.token}
	if body != "" {
		h["Content-Type"] = "application/json"
	}
	return s.raw(method, path, body, h)
}

func (s *testServer) ok(method, path, body string) map[string]any {
	s.t.Helper()
	r := s.call(method, path, body)
	if r.status != http.StatusOK {
		s.t.Fatalf("%s %s: status %d: %s", method, path, r.status, r.body)
	}
	return r.json(s.t)
}

func (s *testServer) action(id, body string) map[string]any {
	s.t.Helper()
	return s.ok("POST", "/api/records/"+id+"/action", body)
}

// snapshotTree returns every file under root with its bytes, .git and .memory
// included.
func snapshotTree(t *testing.T, root string) string {
	t.Helper()
	var b bytes.Buffer
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			fmt.Fprintf(&b, "%s/\n", rel)
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s %d %x\n", rel, len(data), data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}
