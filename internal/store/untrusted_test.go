//go:build unix

package store

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const outsideRecord = "---\nid: lesson.0badc0de\ntitle: outside zebrafish\nlayer: lesson\nscope: global\n" +
	"status: active\nsensitivity: internal\ncreated: 2026-01-01\n---\n\noutside body\n"

func scanProblems(t *testing.T, root string) (records int, problems map[string]string) {
	t.Helper()
	rep, err := ScanWithReport(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rep.Records {
		if strings.Contains(r.Body, "outside body") {
			t.Errorf("record read from outside the home: %s", r.Rel)
		}
	}
	problems = map[string]string{}
	for _, b := range rep.Broken {
		problems[b.Rel] = b.Problem
	}
	return len(rep.Records), problems
}

func TestScanRefusesLinksAndPipes(t *testing.T) {
	root := copyFixtureHome(t)
	before, _ := scanProblems(t, root)

	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte(outsideRecord), 0o600); err != nil {
		t.Fatal(err)
	}
	link := func(target, rel string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(root, rel)); err != nil {
			t.Fatal(err)
		}
	}
	link(outside, "lessons/link.md")
	link(filepath.Join(root, "missing.md"), "lessons/dangling.md")
	// Opening a pipe nobody writes to blocks for ever.
	if err := syscall.Mkfifo(filepath.Join(root, "lessons", "pipe.md"), 0o600); err != nil {
		t.Fatal(err)
	}

	after, problems := scanProblems(t, root)
	if after != before {
		t.Errorf("records = %d, want the %d regular ones", after, before)
	}
	for rel, want := range map[string]string{
		"lessons/link.md":     ProblemSymlink,
		"lessons/dangling.md": ProblemSymlink,
		"lessons/pipe.md":     ProblemSpecialFile,
	} {
		if problems[rel] != want {
			t.Errorf("problem of %s = %q, want %q", rel, problems[rel], want)
		}
	}
}

func TestScanRefusesLayerDirsOutsideHome(t *testing.T) {
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "lessons"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "lessons", "o.md"), []byte(outsideRecord), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("symlinked layer", func(t *testing.T) {
		root := copyFixtureHome(t)
		if err := os.RemoveAll(filepath.Join(root, "lessons")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "lessons"), filepath.Join(root, "lessons")); err != nil {
			t.Fatal(err)
		}
		if _, problems := scanProblems(t, root); problems["lessons"] != ProblemSymlink {
			t.Errorf("problems = %v, want lessons refused as a symlink", problems)
		}
	})
	t.Run("symlinked parent", func(t *testing.T) {
		root := copyFixtureHome(t)
		retargetLessons(t, root, "sub/lessons")
		if err := os.Symlink(outside, filepath.Join(root, "sub")); err != nil {
			t.Fatal(err)
		}
		if _, problems := scanProblems(t, root); problems["sub/lessons"] != ProblemOutside {
			t.Errorf("problems = %v, want sub/lessons refused as outside", problems)
		}
	})
	t.Run("home reached through a symlink", func(t *testing.T) {
		root := copyFixtureHome(t)
		want, _ := scanProblems(t, root)
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(root, alias); err != nil {
			t.Fatal(err)
		}
		if got, _ := scanProblems(t, alias); got != want || got == 0 {
			t.Errorf("records through the alias = %d, want %d", got, want)
		}
	})
}

func TestScanReportsLinkedSubdirs(t *testing.T) {
	root := copyFixtureHome(t)
	before, _ := scanProblems(t, root)

	outside := t.TempDir()
	for _, name := range []string{"o.md", "o.txt"} {
		if err := os.WriteFile(filepath.Join(outside, name), []byte(outsideRecord), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for rel, target := range map[string]string{
		"lessons/sub":      outside,
		"lessons/_sub":     outside,
		"lessons/notes":    filepath.Join(outside, "o.txt"),
		"lessons/dangling": filepath.Join(outside, "missing"),
	} {
		if err := os.Symlink(target, filepath.Join(root, rel)); err != nil {
			t.Fatal(err)
		}
	}

	after, problems := scanProblems(t, root)
	if after != before {
		t.Errorf("records = %d, want the %d regular ones", after, before)
	}
	if problems["lessons/sub"] != ProblemSymlink {
		t.Errorf("problem of lessons/sub = %q, want %q", problems["lessons/sub"], ProblemSymlink)
	}
	for _, rel := range []string{"lessons/_sub", "lessons/notes", "lessons/dangling"} {
		if problem, ok := problems[rel]; ok {
			t.Errorf("%s reported as %q, want it ignored", rel, problem)
		}
	}
}

// retargetLessons points the lesson layer of the fixture taxonomy at dir.
func retargetLessons(t *testing.T, root, dir string) {
	t.Helper()
	path := filepath.Join(root, "schema", "taxonomy.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(string(raw), `"lessons"`, `"`+dir+`"`, 1)
	if next == string(raw) {
		t.Fatal("fixture taxonomy does not name the lessons directory")
	}
	if err := os.WriteFile(path, []byte(next), 0o600); err != nil {
		t.Fatal(err)
	}
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestAtomicWriteModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	path := filepath.Join(dir, "a.md")
	if err := AtomicWrite(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if got := modeOf(t, path); got != 0o600 {
		t.Errorf("new file mode = %04o, want 0600", got)
	}
	if got := modeOf(t, dir); got != 0o700 {
		t.Errorf("new directory mode = %04o, want 0700", got)
	}
	for _, mode := range []os.FileMode{0o600, 0o640, 0o644} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if err := AtomicWrite(path, []byte("two")); err != nil {
			t.Fatal(err)
		}
		if got := modeOf(t, path); got != mode {
			t.Errorf("rewritten file mode = %04o, want %04o kept", got, mode)
		}
	}
}

func TestLockAndRuntimeLogAreOwnerOnly(t *testing.T) {
	root := t.TempDir()
	if err := WithLock(root, func() error { return LogRuntime(root, "line") }); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]os.FileMode{".memory": 0o700, ".memory/.lock": 0o600, runtimeLogName: 0o600} {
		if got := modeOf(t, filepath.Join(root, rel)); got != want {
			t.Errorf("%s mode = %04o, want %04o", rel, got, want)
		}
	}
}
