// Multi-path local commits and git-busy detection, for operations that change
// more than one file (archive, supersede, undo).

package store

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ErrGitBusy reports a rebase or merge in progress: a commit now would record
// conflict markers or land in the middle of the user's operation.
var ErrGitBusy = errors.New("git กำลัง rebase/merge ค้างอยู่ — ทำให้จบก่อน (--continue หรือ --abort)")

// CheckGitBusy returns ErrGitBusy while the repository holding root has a
// rebase or merge in progress. A root outside any repository is not busy. It
// reads the git directory only and runs no git process.
func CheckGitBusy(root string) error {
	dir, err := gitDir(root)
	if err != nil || dir == "" {
		return err
	}
	for _, name := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD"} {
		_, serr := os.Stat(filepath.Join(dir, name))
		if serr == nil {
			return ErrGitBusy
		}
		if !os.IsNotExist(serr) {
			return fmt.Errorf("store: git state: %w", serr)
		}
	}
	return nil
}

// gitDir finds the git directory of root the way git does: the nearest .git in
// root or a parent, which is a "gitdir: <path>" file in linked worktrees and
// submodules. It returns "" outside a repository.
func gitDir(root string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("store: git dir: %w", err)
	}
	for dir := abs; ; {
		entry := filepath.Join(dir, ".git")
		info, serr := os.Stat(entry)
		switch {
		case serr == nil && info.IsDir():
			return entry, nil
		case serr == nil:
			data, rerr := os.ReadFile(entry)
			if rerr != nil {
				return "", fmt.Errorf("store: git dir: %w", rerr)
			}
			target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
			if !ok {
				return "", fmt.Errorf("store: git dir: %s is not a gitdir file", entry)
			}
			target = filepath.FromSlash(strings.TrimSpace(target))
			if !filepath.IsAbs(target) {
				target = filepath.Join(dir, target)
			}
			return target, nil
		case !os.IsNotExist(serr):
			return "", fmt.Errorf("store: git dir: %w", serr)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

// CommitPaths makes one local commit that holds the current state of rels
// (slash-separated, relative to root) and nothing else; other dirty or staged
// files stay as they are. A path missing on disk is committed as a removal
// when HEAD has it, and is dropped from the index otherwise. When HEAD already
// holds the state of every path — another writer, such as the stop hook,
// committed it first — that is success without a commit. It never pushes.
func CommitPaths(root string, rels []string, msg string) error {
	if !isGitRepo(root) {
		return fmt.Errorf("%s is not a git repository — changes persisted but not committed", root)
	}
	if err := CheckGitBusy(root); err != nil {
		return err
	}
	bin, err := exec.LookPath(gitBin)
	if err != nil {
		return fmt.Errorf("git unavailable: %w — changes persisted but not committed", err)
	}
	git := func(args ...string) (string, error) {
		// Paths are file names, never patterns. Hermetic identity, like commitMsg.
		cmd := exec.Command(bin, append([]string{"-C", root, "--literal-pathspecs",
			"-c", "user.name=mem-engine", "-c", "user.email=mem-engine@localhost"}, args...)...)
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			detail := strings.TrimSpace(stderr.String())
			if detail == "" {
				detail = strings.TrimSpace(stdout.String())
			}
			return "", fmt.Errorf("git %s: %w: %s", args[0], err, truncRunes(firstLine(detail), 200))
		}
		return stdout.String(), nil
	}

	var present, missing []string
	for _, rel := range rels {
		switch _, serr := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); {
		case serr == nil:
			present = append(present, rel)
		case os.IsNotExist(serr):
			missing = append(missing, rel)
		default:
			return fmt.Errorf("commit %s: %w", rel, serr)
		}
	}

	head, err := headBlobs(git, rels)
	if err != nil {
		return err
	}
	paths := append([]string(nil), present...)
	var unindex []string
	for _, rel := range missing {
		if _, ok := head[rel]; ok {
			paths = append(paths, rel)
		} else {
			unindex = append(unindex, rel)
		}
	}
	if len(unindex) > 0 {
		_, err = git(append([]string{"rm", "--cached", "--quiet", "--ignore-unmatch", "--"}, unindex...)...)
	}
	if err == nil && len(present) > 0 {
		_, err = git(append([]string{"add", "--"}, present...)...)
	}
	// Checked even when the index was not writable: the writer holding it may
	// be the one that committed these paths.
	if headHolds(git, present, missing) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = git(append([]string{"commit", "-m", msg, "--"}, paths...)...)
	if err != nil && headHolds(git, present, missing) {
		return nil // committed by someone else since the check above
	}
	return err
}

// headBlobs maps each of rels that HEAD contains to its blob id. A repository
// without commits contains none.
func headBlobs(git func(...string) (string, error), rels []string) (map[string]string, error) {
	blobs := make(map[string]string, len(rels))
	if _, err := git("rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return blobs, nil // unborn branch
		}
		return nil, err
	}
	out, err := git(append([]string{"ls-tree", "-z", "HEAD", "--"}, rels...)...)
	if err != nil {
		return nil, err
	}
	for _, entry := range strings.Split(out, "\x00") {
		// "<mode> <type> <id>\t<path>"
		meta, path, ok := strings.Cut(entry, "\t")
		if fields := strings.Fields(meta); ok && len(fields) == 3 {
			blobs[path] = fields[2]
		}
	}
	return blobs, nil
}

// headHolds reports whether HEAD equals the working tree for the given paths.
// A git failure reads as "no": the caller then reports its own error.
func headHolds(git func(...string) (string, error), present, missing []string) bool {
	head, err := headBlobs(git, append(append([]string(nil), present...), missing...))
	if err != nil || len(head) != len(present) {
		return false
	}
	if len(present) == 0 {
		return true
	}
	out, err := git(append([]string{"hash-object", "--"}, present...)...)
	if err != nil {
		return false
	}
	ids := strings.Fields(out)
	if len(ids) != len(present) {
		return false
	}
	for i, rel := range present {
		if head[rel] != ids[i] {
			return false
		}
	}
	return true
}
