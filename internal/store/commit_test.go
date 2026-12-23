// CommitPaths, git-busy detection and the bounded lock.
package store

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// commitHome is a repository with one commit (a.md, gone.md, other.md) plus
// unrelated work: other.md is dirty, staged.md is staged.
func commitHome(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	gitInit(t, root)
	for _, rel := range []string{"a.md", "gone.md", "other.md"} {
		putFile(t, root, rel, "base\n")
	}
	mustGit(t, root, "add", "-A")
	mustGit(t, root, "commit", "-q", "-m", "base")
	putFile(t, root, "other.md", "dirty\n")
	putFile(t, root, "staged.md", "staged\n")
	mustGit(t, root, "add", "staged.md")
	return root
}

func putFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func dropFile(t *testing.T, root, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

func mustGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := gitOut(t, root, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

// lastCommit lists the last commit as "<status> <path>" lines.
func lastCommit(t *testing.T, root string) string {
	t.Helper()
	out := mustGit(t, root, "show", "--root", "--no-renames", "--format=", "--name-status", "HEAD")
	return strings.TrimSpace(strings.ReplaceAll(out, "\t", " "))
}

func TestCommitPathsCases(t *testing.T) {
	const unrelated = " M other.md\nA  staged.md\n"
	cases := []struct {
		name  string
		setup func(t *testing.T, root string)
		rels  []string
		want  string // lastCommit; "" = no new commit
	}{
		{"tracked and modified", func(t *testing.T, root string) {
			putFile(t, root, "a.md", "new\n")
		}, []string{"a.md"}, "M a.md"},
		{"untracked", func(t *testing.T, root string) {
			putFile(t, root, "dir/new.md", "new\n")
		}, []string{"dir/new.md"}, "A dir/new.md"},
		{"staged only", func(t *testing.T, root string) {
			putFile(t, root, "s.md", "one\n")
			mustGit(t, root, "add", "s.md")
			putFile(t, root, "s.md", "two\n")
		}, []string{"s.md"}, "A s.md"},
		{"tracked and removed, with its copy", func(t *testing.T, root string) {
			dropFile(t, root, "gone.md")
			putFile(t, root, "_archive/gone.md", "archived\n")
		}, []string{"_archive/gone.md", "gone.md"}, "A _archive/gone.md\nD gone.md"},
		{"removed from the index too", func(t *testing.T, root string) {
			mustGit(t, root, "rm", "-q", "gone.md")
		}, []string{"gone.md"}, "D gone.md"},
		{"staged only and removed, with its copy", func(t *testing.T, root string) {
			putFile(t, root, "s.md", "one\n")
			mustGit(t, root, "add", "s.md")
			dropFile(t, root, "s.md")
			putFile(t, root, "_archive/s.md", "one\n")
		}, []string{"_archive/s.md", "s.md"}, "A _archive/s.md"},
		{"staged only and removed", func(t *testing.T, root string) {
			putFile(t, root, "s.md", "one\n")
			mustGit(t, root, "add", "s.md")
			dropFile(t, root, "s.md")
		}, []string{"s.md"}, ""},
		{"untracked and removed, with its copy", func(t *testing.T, root string) {
			putFile(t, root, "_archive/u.md", "one\n")
		}, []string{"_archive/u.md", "u.md"}, "A _archive/u.md"},
		{"already committed by someone else", func(t *testing.T, root string) {
			putFile(t, root, "a.md", "new\n")
			mustGit(t, root, "commit", "-q", "-m", "first", "--", "a.md")
		}, []string{"a.md"}, ""},
		{"back to HEAD after a failed commit", func(t *testing.T, root string) {
			putFile(t, root, "a.md", "new\n")
			mustGit(t, root, "add", "a.md")
			putFile(t, root, "a.md", "base\n")
		}, []string{"a.md"}, ""},
		{"a name that looks like a pattern", func(t *testing.T, root string) {
			putFile(t, root, "[o]ther.md", "new\n") // as a pattern it matches the dirty other.md
		}, []string{"[o]ther.md"}, "A [o]ther.md"},
		{"a non-ASCII name", func(t *testing.T, root string) {
			putFile(t, root, "บทเรียน.md", "new\n")
			mustGit(t, root, "config", "core.quotePath", "false")
		}, []string{"บทเรียน.md"}, "A บทเรียน.md"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := commitHome(t)
			c.setup(t, root)
			head := mustGit(t, root, "rev-parse", "HEAD")
			if err := CommitPaths(root, c.rels, "msg"); err != nil {
				t.Fatalf("CommitPaths: %v", err)
			}
			moved := mustGit(t, root, "rev-parse", "HEAD") != head
			if moved != (c.want != "") {
				t.Fatalf("new commit = %v, want %v", moved, c.want != "")
			}
			if got := lastCommit(t, root); moved && got != c.want {
				t.Errorf("commit holds:\n%s\nwant:\n%s", got, c.want)
			}
			if got := mustGit(t, root, "status", "--porcelain"); got != unrelated {
				t.Errorf("status after the commit:\n%q\nwant only the unrelated work:\n%q", got, unrelated)
			}
			if got := mustGit(t, root, "show", ":staged.md"); got != "staged\n" {
				t.Errorf("staged content = %q", got)
			}
		})
	}
}

func TestCommitPathsWithoutCommits(t *testing.T) {
	root := t.TempDir()
	gitInit(t, root)
	putFile(t, root, "staged.md", "staged\n")
	putFile(t, root, "s.md", "one\n")
	mustGit(t, root, "add", "-A")
	dropFile(t, root, "s.md")
	putFile(t, root, "_archive/s.md", "one\n")
	putFile(t, root, "loose.md", "loose\n")

	if err := CommitPaths(root, []string{"_archive/s.md", "s.md"}, "first"); err != nil {
		t.Fatalf("CommitPaths: %v", err)
	}
	if got := lastCommit(t, root); got != "A _archive/s.md" {
		t.Errorf("first commit holds %q", got)
	}
	if got := mustGit(t, root, "status", "--porcelain"); got != "A  staged.md\n?? loose.md\n" {
		t.Errorf("status = %q, want the unrelated files untouched", got)
	}
}

func TestCommitPathsFailures(t *testing.T) {
	if err := CommitPaths(t.TempDir(), []string{"a.md"}, "msg"); err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Errorf("no repository: err = %v", err)
	}

	root := commitHome(t)
	putFile(t, root, "a.md", "new\n")
	putFile(t, root, ".git/index.lock", "")
	if err := CommitPaths(root, []string{"a.md"}, "msg"); err == nil || !strings.Contains(err.Error(), "index.lock") {
		t.Errorf("held index.lock: err = %v, want git's own message", err)
	}
	// The holder may be the writer that already committed the content.
	putFile(t, root, "a.md", "base\n")
	if err := CommitPaths(root, []string{"a.md"}, "msg"); err != nil {
		t.Errorf("held index.lock with the content in HEAD: %v", err)
	}
	dropFile(t, root, ".git/index.lock")

	putFile(t, root, ".git/MERGE_HEAD", mustGit(t, root, "rev-parse", "HEAD"))
	putFile(t, root, "a.md", "new\n")
	if err := CommitPaths(root, []string{"a.md"}, "msg"); !errors.Is(err, ErrGitBusy) {
		t.Errorf("during a merge: err = %v, want ErrGitBusy", err)
	}
}

// The stop hook commits between our "git add" and "git commit": git then finds
// nothing to commit, and the content is in HEAD all the same.
func TestCommitPathsRaceWithAnotherCommit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the git shim is a POSIX /bin/sh script")
	}
	root := commitHome(t)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(t.TempDir(), "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" commit \"*)\n" +
		"  \"" + git + "\" -C \"$2\" -c user.name=t -c user.email=t@example.invalid commit -q -m rival -- a.md || exit 9 ;;\nesac\n" +
		"exec \"" + git + "\" \"$@\"\n"
	if err := os.WriteFile(shim, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	putFile(t, root, "a.md", "new\n")
	withGitBin(t, shim)
	if err := CommitPaths(root, []string{"a.md"}, "msg"); err != nil {
		t.Fatalf("CommitPaths: %v", err)
	}
	if got := strings.TrimSpace(mustGit(t, root, "log", "-1", "--format=%s")); got != "rival" {
		t.Fatalf("last commit = %q, want the other writer's", got)
	}
}

func TestCheckGitBusy(t *testing.T) {
	root := commitHome(t)
	putFile(t, root, ".gitignore", "wt/\n")
	linked := filepath.Join(root, "wt")
	mustGit(t, root, "worktree", "add", "-q", linked)
	if info, err := os.Stat(filepath.Join(linked, ".git")); err != nil || info.IsDir() {
		t.Fatalf("precondition: a linked worktree has a .git file (%v)", err)
	}
	// A relative gitdir, as submodules have.
	sub := filepath.Join(root, "sub")
	putFile(t, root, "sub/.git", "gitdir: ../.git/worktrees/wt\n")

	busy := func(dir string) bool {
		t.Helper()
		err := CheckGitBusy(dir)
		if err != nil && !errors.Is(err, ErrGitBusy) {
			t.Fatalf("CheckGitBusy(%s): %v", dir, err)
		}
		return err != nil
	}
	if busy(root) || busy(linked) || busy(sub) || busy(t.TempDir()) {
		t.Fatal("an idle repository or a plain directory is reported busy")
	}
	for _, marker := range []string{"rebase-merge/head-name", "rebase-apply/next", "MERGE_HEAD"} {
		putFile(t, root, ".git/"+marker, "x\n")
		if !busy(root) || !busy(filepath.Join(root, "nested")) {
			t.Errorf("%s: main worktree not reported busy", marker)
		}
		if busy(linked) {
			t.Errorf("%s: the main worktree's state leaked into the linked one", marker)
		}
		top, _, _ := strings.Cut(marker, "/")
		if err := os.RemoveAll(filepath.Join(root, ".git", top)); err != nil {
			t.Fatal(err)
		}
		putFile(t, root, ".git/worktrees/wt/"+marker, "x\n")
		if !busy(linked) || !busy(sub) {
			t.Errorf("%s: linked worktree not reported busy", marker)
		}
		if err := os.RemoveAll(filepath.Join(root, ".git/worktrees/wt", top)); err != nil {
			t.Fatal(err)
		}
	}
	putFile(t, root, "bad/.git", "nonsense\n")
	if err := CheckGitBusy(filepath.Join(root, "bad")); err == nil || errors.Is(err, ErrGitBusy) {
		t.Errorf("a malformed .git file: err = %v, want a plain error", err)
	}
}

func TestTryWithLock(t *testing.T) {
	root := t.TempDir()
	ran := 0
	run := func() error { ran++; return nil }

	if err := WithLock(root, func() error {
		locked, err := TryWithLock(root, time.Millisecond, run)
		if locked || err != nil || ran != 0 {
			t.Errorf("held lock: locked=%v err=%v ran=%d, want a clean give-up", locked, err, ran)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	boom := errors.New("boom")
	if locked, err := TryWithLock(root, 0, func() error { return boom }); !locked || !errors.Is(err, boom) {
		t.Errorf("free lock: locked=%v err=%v, want true and fn's error", locked, err)
	}
	// Released again, also after an error.
	if locked, err := TryWithLock(root, 0, run); !locked || err != nil || ran != 1 {
		t.Errorf("after release: locked=%v err=%v ran=%d", locked, err, ran)
	}
}
