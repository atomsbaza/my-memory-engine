//go:build unix

package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A symlinked record must not bring a file from outside the home into any
// output, not even when an older version already indexed it.
func TestSymlinkedRecordStaysOut(t *testing.T) {
	home := fixtureHome(t)
	putPrivate(t, home, "internal", "zebrafish pangolin checklist wombat")
	for _, dir := range []string{"rules", "projects", "decisions", "handoffs", "knowledge"} {
		if err := os.Remove(filepath.Join(home, dir, "private-zebrafish.md")); err != nil {
			t.Fatal(err)
		}
	}
	code, out, stderr := runHome(t, home, "", "reindex")
	mustCode(t, ExitOK, code, out, stderr, "reindex")

	path := filepath.Join(home, "lessons", "private-zebrafish.md")
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.Rename(path, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}

	check := func(state string) {
		for _, argv := range [][]string{
			{"hook", "--event", "user-prompt", "--query", "zebrafish pangolin checklist"},
			{"search", "zebrafish pangolin"},
			{"show", "lesson.aaaa9999"},
			{"context", "--query", "zebrafish pangolin checklist"},
		} {
			_, out, stderr := runHome(t, home, "", argv...)
			if strings.Contains(out+stderr, "wombat") {
				t.Errorf("%s: %v printed the file outside the home:\n%s", state, argv, out)
			}
		}
	}
	check("old index")
	code, out, stderr = runHome(t, home, "", "reindex")
	mustCode(t, ExitOK, code, out, stderr, "reindex")
	check("new index")

	code, out, stderr = runHome(t, home, "", "verify")
	if code == ExitOK || !strings.Contains(out+stderr, "lessons/private-zebrafish.md: เป็น symlink") {
		t.Errorf("verify exit %d does not report the symlink:\n%s%s", code, out, stderr)
	}
}

// Everything the engine creates in a new home is closed to other users.
func TestNewHomeIsOwnerOnly(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	code, out, stderr := runMain(t, "", "init", home)
	mustCode(t, ExitOK, code, out, stderr, "init")
	const body = "**Rule.** zebrafish\n**NOT.** wombat\n**Evidence.** test\n"
	for _, argv := range [][]string{
		{"add", "--layer", "lesson", "--scope", "global", "--title", "zebrafish", "--file", "-"},
		{"reindex"},
		{"hook", "--event", "user-prompt", "--query", "zebrafish"},
	} {
		code, out, stderr := runHome(t, home, body, argv...)
		mustCode(t, ExitOK, code, out, stderr, argv[0])
	}
	seen := 0
	err := filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			return fs.SkipDir // git's own files; the 0700 home covers them
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		seen++
		if mode := info.Mode().Perm(); mode&0o077 != 0 {
			t.Errorf("%s is open to other users: %04o", p, mode)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 8 {
		t.Errorf("walked only %d entries", seen)
	}
}

func TestDoctorNotesOpenHome(t *testing.T) {
	home := fixtureHome(t)
	for mode, want := range map[os.FileMode]bool{0o755: true, 0o700: false} {
		if err := os.Chmod(home, mode); err != nil {
			t.Fatal(err)
		}
		_, out, _ := runHome(t, home, "", "doctor")
		if got := strings.Contains(out, "chmod 700"); got != want {
			t.Errorf("mode %04o: note = %v, want %v:\n%s", mode, got, want, out)
		}
	}
}
