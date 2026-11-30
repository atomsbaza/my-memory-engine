package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupTemporalTestHome(t *testing.T) (string, func(args ...string) (int, string)) {
	t.Helper()
	home := t.TempDir()
	for _, dir := range []string{".memory", "lessons", "decisions", "knowledge", "projects", "rules"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	d1 := "---\nid: decision.11111111\nlayer: decision\nscope: global\nstatus: superseded\nsensitivity: internal\nconfidence: 0.95\nuses: 3\ncreated: 2026-10-01\nvalid_from: 2026-10-01\nvalid_to: 2026-11-01\nsuperseded_by: decision.22222222\nsource: test\ntitle: Legacy DB\nsummary: Legacy DB\n---\n\nUse Postgres 15 database engine.\n"
	d2 := "---\nid: decision.22222222\nlayer: decision\nscope: global\nstatus: active\nsensitivity: internal\nconfidence: 0.95\nuses: 3\ncreated: 2026-11-01\nvalid_from: 2026-11-01\nsupersedes: decision.11111111\nsource: test\ntitle: Modern DB\nsummary: Modern DB\n---\n\nUse Postgres 17 database engine.\n"
	if err := os.WriteFile(filepath.Join(home, "decisions", "d1.md"), []byte(d1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "decisions", "d2.md"), []byte(d2), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (int, string) {
		var out, errBuf bytes.Buffer
		full := append([]string{"--home", home}, args...)
		code := Main(full, &out, &errBuf)
		return code, out.String() + errBuf.String()
	}
	return home, run
}

func TestCLISearchAsOf(t *testing.T) {
	_, run := setupTemporalTestHome(t)

	if code, out := run("search", "--as-of", "2026-10-15", "Postgres"); code != ExitOK || !strings.Contains(out, "decision.11111111") || strings.Contains(out, "decision.22222222") {
		t.Fatalf("search --as-of 2026-10-15 unexpected (%d): %s", code, out)
	}
	if code, out := run("search", "--as-of", "2026-11-15", "Postgres"); code != ExitOK || !strings.Contains(out, "decision.22222222") || strings.Contains(out, "decision.11111111") {
		t.Fatalf("search --as-of 2026-11-15 unexpected (%d): %s", code, out)
	}
	if code, _ := run("search", "--as-of", "2026-99-99", "Postgres"); code == ExitOK {
		t.Fatalf("expected non-zero exit for invalid --as-of date")
	}
}

func TestCLIContextAsOf(t *testing.T) {
	_, run := setupTemporalTestHome(t)

	code, out := run("context", "--no-touch", "--scope", "global", "--as-of", "2026-10-15", "--query", "Postgres")
	if code != ExitOK || !strings.Contains(out, "decision.11111111") || strings.Contains(out, "decision.22222222") {
		t.Fatalf("context --as-of 2026-10-15 unexpected (%d): %s", code, out)
	}
}

func TestCLISearchMultiHopPPR(t *testing.T) {
	home := t.TempDir()
	for _, dir := range []string{".memory", "lessons", "decisions", "knowledge", "projects", "rules"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	l1 := "---\nid: lesson.aaaaaaaa\nlayer: lesson\nscope: global\nstatus: active\nsensitivity: internal\ncreated: 2026-11-20\nsource: test\ntitle: OAuth PKCE\nevidence: [decision.bbbbbbbb]\nsummary: OAuth PKCE\n---\n\nAlways use oauth pkce challenge.\n"
	d1 := "---\nid: decision.bbbbbbbb\nlayer: decision\nscope: global\nstatus: active\nsensitivity: internal\ncreated: 2026-11-20\nsource: test\ntitle: Token Rotation\nsummary: Token Rotation\n---\n\nRotate refresh tokens; see [id: lesson.cccccccc].\n"
	l2 := "---\nid: lesson.cccccccc\nlayer: lesson\nscope: global\nstatus: active\nsensitivity: internal\ncreated: 2026-11-20\nsource: test\ntitle: Enclave Storage\nsummary: Enclave Storage\n---\n\nStore secrets in hardware enclave.\n"
	for name, body := range map[string]string{
		"lessons/l1.md":   l1,
		"decisions/d1.md": d1,
		"lessons/l2.md":   l2,
	} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out, errBuf bytes.Buffer
	code := Main([]string{"--home", home, "search", "--scores", "oauth pkce"}, &out, &errBuf)
	if code != ExitOK {
		t.Fatalf("search failed (%d): %s", code, errBuf.String())
	}
	s := out.String()
	if !strings.Contains(s, "lesson.aaaaaaaa") || !strings.Contains(s, "decision.bbbbbbbb") || !strings.Contains(s, "lesson.cccccccc") {
		t.Fatalf("expected 2-hop PPR results in CLI search, got:\n%s", s)
	}
}
