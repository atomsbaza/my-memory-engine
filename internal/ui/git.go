// Read-only git queries for the status bar and record history. Every call has a
// timeout, takes no optional lock (so a GET writes nothing) and takes no
// argument that came from a client.

package ui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

const (
	gitTimeout   = 5 * time.Second
	historyLimit = 50
)

type storeView struct {
	Name      string `json:"name"`
	Git       bool   `json:"git"`
	HasRemote bool   `json:"has_remote"`
	Ahead     *int   `json:"ahead"` // null without an upstream
	Dirty     int    `json:"dirty"`
	GitBusy   bool   `json:"git_busy"`
}

func (s *Server) git(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", s.opt.Root}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return string(out), err
}

// exitStatus reports whether git ran and ended with the given status.
func exitStatus(err error, code int) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == code
}

// isRepo reports whether the home is the top of its own git work tree, the same
// rule the store commits by. No git binary or no repository is a normal state.
func (s *Server) isRepo(ctx context.Context) (bool, error) {
	if _, err := os.Stat(filepath.Join(s.opt.Root, ".git")); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	out, err := s.git(ctx, "rev-parse", "--is-inside-work-tree")
	if errors.Is(err, exec.ErrNotFound) || exitStatus(err, 128) {
		return false, nil
	}
	return strings.TrimSpace(out) == "true", err
}

// gitStatus also reports whether git leaves the recall log alone.
func (s *Server) gitStatus(ctx context.Context) (storeView, bool, error) {
	v := storeView{Name: s.opt.Name}
	busy := store.CheckGitBusy(s.opt.Root)
	if busy != nil && !errors.Is(busy, store.ErrGitBusy) {
		return v, false, busy
	}
	v.GitBusy = busy != nil
	repo, err := s.isRepo(ctx)
	if err != nil || !repo {
		return v, true, err // nothing commits the log without git
	}
	v.Git = true

	remotes, err := s.git(ctx, "remote")
	if err != nil {
		return v, false, err
	}
	v.HasRemote = strings.TrimSpace(remotes) != ""

	// Fails without an upstream or a first commit; both leave ahead unknown.
	if out, aerr := s.git(ctx, "rev-list", "--count", "@{u}..HEAD"); aerr == nil {
		n, perr := strconv.Atoi(strings.TrimSpace(out))
		if perr != nil {
			return v, false, perr
		}
		v.Ahead = &n
	} else if !exitStatus(aerr, 128) {
		return v, false, aerr
	}

	dirty, err := s.git(ctx, "status", "--porcelain", "--untracked-files=all", "--", ".")
	if err != nil {
		return v, false, err
	}
	for _, line := range strings.Split(dirty, "\n") {
		if line != "" {
			v.Dirty++
		}
	}

	// check-ignore says "not ignored" for a tracked file too, which is right:
	// git would commit it.
	_, err = s.git(ctx, "check-ignore", "-q", "--", domain.RecallLogRel)
	if exitStatus(err, 1) {
		return v, false, nil
	}
	return v, err == nil, err
}

// gitHistory lists the commits of one record file, newest first. rel comes
// from the scan. Only exact renames are followed: a looser match can jump into
// another record's history.
func (s *Server) gitHistory(ctx context.Context, rel string) ([]commitView, error) {
	out := []commitView{}
	repo, err := s.isRepo(ctx)
	if err != nil || !repo {
		return out, err
	}
	if _, err := s.git(ctx, "rev-parse", "--verify", "--quiet", "HEAD"); exitStatus(err, 1) {
		return out, nil // no commit yet
	} else if err != nil {
		return nil, err
	}
	log, err := s.git(ctx, "--literal-pathspecs", "log", "--follow", "-M100%", "--no-show-signature",
		"--no-decorate", "-n", strconv.Itoa(historyLimit), "--date=short", "--format=%h%x1f%ad%x1f%s", "--", rel)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(log, "\n") {
		if f := strings.SplitN(line, "\x1f", 3); len(f) == 3 {
			out = append(out, commitView{SHA: f[0], Date: f[1], Subject: f[2]})
		}
	}
	return out, nil
}
