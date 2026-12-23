// Curation tests (keep, cite, archive, scope, supersede, undo). Every record
// is parsed from disk, so numeric fields arrive as strings. Interleavings are
// forced through the write seams or by holding the lock.
package domain

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	stdsync "sync"
	"testing"

	"github.com/atomsbaza/my-memory-engine/internal/codec"
	"github.com/atomsbaza/my-memory-engine/internal/index"
	"github.com/atomsbaza/my-memory-engine/internal/store"
	"github.com/atomsbaza/my-memory-engine/internal/sync"
)

const (
	curOld = "lesson.eeee0001"
	curNew = "lesson.eeee0002"
	// unrelatedStatus is what curateHome leaves dirty and staged.
	unrelatedStatus = "A  notes.txt\n M projects/alpha-project.eeee0001.md\n"
)

// curateHome is a git home with two engine-written lessons, plus unrelated
// dirty and staged files that no operation may commit.
func curateHome(t *testing.T) string {
	t.Helper()
	root := copyHome(t)
	numbers := func(fm codec.Frontmatter) { fm["uses"] = 2; fm["successes"] = 1 }
	writeRecFile(t, root, "lesson", curOld, "old way", "old body\n", numbers)
	writeRecFile(t, root, "lesson", curNew, "new way", "new body\n", numbers)
	writeText(t, root, ".gitignore", ".memory/\n")
	gitInit(t, root)
	p := "projects/alpha-project.eeee0001.md"
	writeText(t, root, p, readRel(t, root, p)+"unrelated edit\n")
	writeText(t, root, "notes.txt", "unrelated\n")
	gitRun(t, root, "add", "notes.txt")
	return root
}

func writeText(t *testing.T, root, rel, text string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitRun(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := execCommand(root, args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}

// tree maps every file outside .git and .memory to its content.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == ".memory" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = readRel(t, root, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func wantTree(t *testing.T, root string, want map[string]string) {
	t.Helper()
	got := tree(t, root)
	for rel := range want {
		if got[rel] != want[rel] {
			t.Errorf("%s:\n got %q\nwant %q", rel, got[rel], want[rel])
		}
	}
	for rel := range got {
		if _, ok := want[rel]; !ok {
			t.Errorf("unexpected file %s", rel)
		}
	}
}

// curateOps lists every operation once, on curOld.
var curateOps = []struct {
	action string
	run    func(root string) (Change, error)
}{
	{"scope", func(root string) (Change, error) { return SetScope(root, curOld, "project:x") }},
	{"archive", func(root string) (Change, error) { return ArchiveOne(root, curOld) }},
	{"keep", func(root string) (Change, error) { return MarkReviewed(root, curOld) }},
	{"cite", func(root string) (Change, error) { return CiteOne(root, curOld) }},
	{"supersede", func(root string) (Change, error) { return SupersedeOne(root, curOld, curNew) }},
}

// Each operation changes exactly the lines it is about, commits exactly its
// own files and can be undone to the original bytes.
func TestCurateOperations(t *testing.T) {
	d := today()
	oldRel := "lessons/2026-01-01-old-way.md"
	newRel := "lessons/2026-01-01-new-way.md"
	const tail = "expires: none\nstatus: active\nsensitivity: internal\n"
	edits := map[string]func(m map[string]string){
		"scope": func(m map[string]string) {
			m[oldRel] = strings.Replace(m[oldRel], "scope: global", "scope: project:x", 1)
		},
		"archive": func(m map[string]string) {
			doc := strings.Replace(m[oldRel], "created:", "archived_at: "+d+"\ncreated:", 1)
			delete(m, oldRel)
			m["_archive/lesson/2026-01-01-old-way.md"] = strings.Replace(doc, "status: active", "status: archived", 1)
		},
		"keep": func(m map[string]string) {
			m[oldRel] = strings.Replace(m[oldRel], tail, tail+"reviewed_at: "+d+"\n", 1)
		},
		"cite": func(m map[string]string) {
			doc := strings.Replace(m[oldRel], tail, tail+"reviewed_at: "+d+"\n", 1)
			doc = strings.Replace(doc, "last_used: 2026-01-01", "last_used: "+d, 1)
			m[oldRel] = strings.Replace(doc, "uses: 2", "uses: 3", 1)
		},
		"supersede": func(m map[string]string) {
			doc := strings.Replace(m[oldRel], tail, tail+"valid_to: "+d+"\n", 1)
			doc = strings.Replace(doc, "status: active", "status: superseded", 1)
			m[oldRel] = strings.Replace(doc, "created:", "superseded_by: "+curNew+"\ncreated:", 1)
			m[newRel] = strings.Replace(m[newRel], "created:", "supersedes: "+curOld+"\ncreated:", 1)
		},
	}
	for _, op := range curateOps {
		t.Run(op.action, func(t *testing.T) {
			root := curateHome(t)
			original := tree(t, root)
			want := tree(t, root)
			edits[op.action](want)

			ch, err := op.run(root)
			if err != nil {
				t.Fatal(err)
			}
			if ch.ID != curOld || ch.Action != op.action || !ch.Committed || ch.Reason != "" {
				t.Fatalf("change = %+v, want a committed %s of %s", ch, op.action, curOld)
			}
			wantTree(t, root, want)
			if st := gitRun(t, root, "status", "--porcelain"); st != unrelatedStatus {
				t.Errorf("status = %q, want only the unrelated work %q", st, unrelatedStatus)
			}
			if subject := gitRun(t, root, "log", "-1", "--format=%s"); !strings.HasPrefix(subject, op.action+"(global): "+curOld) {
				t.Errorf("commit subject = %q", subject)
			}
			if problems, _, err := Verify(root); err != nil || len(problems) != 0 {
				t.Errorf("verify after %s: %v, %v", op.action, problems, err)
			}

			undone, err := UndoChange(root, ch)
			if err != nil {
				t.Fatalf("undo: %v", err)
			}
			if !undone.Committed || undone.ID != curOld || undone.Action != op.action {
				t.Fatalf("undo change = %+v", undone)
			}
			if op.action == "cite" { // last_used is a fact about reads, not part of the decision
				original[oldRel] = strings.Replace(original[oldRel], "last_used: 2026-01-01", "last_used: "+d, 1)
			}
			wantTree(t, root, original)
			if st := gitRun(t, root, "status", "--porcelain"); st != unrelatedStatus {
				t.Errorf("status after undo = %q, want %q", st, unrelatedStatus)
			}

			if _, err := UndoChange(root, ch); !errors.Is(err, ErrChanged) {
				t.Errorf("second undo: err = %v, want ErrChanged", err)
			}
		})
	}
}

func TestCurateRefusals(t *testing.T) {
	root := curateHome(t)
	writeRecFile(t, root, "lesson", "lesson.eeee0003", "dup one", "a\n", nil)
	writeRecFile(t, root, "lesson", "lesson.eeee0003", "dup two", "b\n", nil)
	writeRecFile(t, root, "lesson", "lesson.eeee0004", "gone", "c\n", func(fm codec.Frontmatter) { fm["status"] = "superseded" })
	writeRecFile(t, root, "lesson", "lesson.eeee0005", "escape", "d\n", func(fm codec.Frontmatter) { fm["layer"] = "../../outside" })
	before := tree(t, root)
	head := gitRun(t, root, "rev-parse", "HEAD")

	do := func(_ Change, err error) error { return err }
	cases := []struct {
		name string
		err  error
		want error
	}{
		{"unknown id", do(CiteOne(root, "lesson.ffffffff")), ErrNotFound},
		{"prefix is not an id", do(CiteOne(root, "lesson.eeee000")), ErrNotFound},
		{"empty id", do(CiteOne(root, "")), ErrNotFound},
		{"duplicated id", do(MarkReviewed(root, "lesson.eeee0003")), ErrInvalid},
		{"inactive record", do(MarkReviewed(root, "lesson.eeee0004")), ErrInvalid},
		{"current scope", do(SetScope(root, curOld, "global")), ErrInvalid},
		{"unknown scope form", do(SetScope(root, curOld, "team:x")), ErrInvalid},
		{"scope with a newline", do(SetScope(root, curOld, "project:x\nstatus: archived")), ErrInvalid},
		{"archive outside the archive", do(ArchiveOne(root, "lesson.eeee0005")), ErrInvalid},
		{"supersede itself", do(SupersedeOne(root, curOld, curOld)), ErrInvalid},
		{"inactive replacement", do(SupersedeOne(root, curOld, "lesson.eeee0004")), ErrInvalid},
		{"already superseded", do(SupersedeOne(root, "lesson.eeee0004", curNew)), ErrInvalid},
		{"unknown replacement", do(SupersedeOne(root, curOld, "lesson.ffffffff")), ErrNotFound},
		{"undo of nothing", do(UndoChange(root, Change{ID: curOld})), ErrInvalid},
		{"undo outside the home", do(UndoChange(root, Change{ID: curOld, Files: []FileChange{{Rel: "../x", Before: []byte("x")}}})), ErrInvalid},
	}
	for _, c := range cases {
		if !errors.Is(c.err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, c.err, c.want)
		}
	}
	wantTree(t, root, before)
	if got := gitRun(t, root, "rev-parse", "HEAD"); got != head {
		t.Errorf("a refused operation committed: %s", gitRun(t, root, "log", "--stat", "-1"))
	}
}

// A defect the record already had does not block curation; a new one does.
func TestCurateLegacyRecord(t *testing.T) {
	root := curateHome(t)
	const id = "lesson.eeee0006"
	doc := "---\nid: " + id + "\nlayer: lesson\nscope: global\ncreated: long ago\nuses: many\n" +
		"evidence: [\"one, two\"]\nstatus: active\n---\nbody without a blank line"
	writeText(t, root, "lessons/legacy.md", doc)

	if _, err := SetScope(root, id, "nowhere"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad scope on a legacy record: err = %v, want ErrInvalid", err)
	}
	if got := readRel(t, root, "lessons/legacy.md"); got != doc {
		t.Fatalf("a refused operation wrote:\n%s", got)
	}
	ch, err := SetScope(root, id, "project:x")
	if err != nil || !ch.Committed {
		t.Fatalf("SetScope = %+v, %v", ch, err)
	}
	if got, want := readRel(t, root, "lessons/legacy.md"), strings.Replace(doc, "global", "project:x", 1); got != want {
		t.Fatalf("unrelated bytes changed:\n got %q\nwant %q", got, want)
	}
}

func TestSupersedeOneKeepsExistingLinks(t *testing.T) {
	root := curateHome(t)
	if _, err := SupersedeOne(root, curOld, curNew); err != nil {
		t.Fatal(err)
	}
	ch, err := SupersedeOne(root, "lesson.bbbb0001", curNew)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Files) != 1 {
		t.Errorf("files = %d, want only the old record", len(ch.Files))
	}
	if got := strField(recByID(t, root, curNew).Front, "supersedes"); got != curOld {
		t.Errorf("supersedes = %q, want the first link %q", got, curOld)
	}
	if got := strField(recByID(t, root, "lesson.bbbb0001").Front, "superseded_by"); got != curNew {
		t.Errorf("superseded_by = %q, want %q", got, curNew)
	}
}

// --- failures ----------------------------------------------------------------

func seamWrite(t *testing.T, fn func(path string, content []byte) error) {
	t.Helper()
	prev := curateWrite
	t.Cleanup(func() { curateWrite = prev })
	curateWrite = fn
}

func seamRemove(t *testing.T, fn func(path string) error) {
	t.Helper()
	prev := curateRemove
	t.Cleanup(func() { curateRemove = prev })
	curateRemove = fn
}

func TestCurateFailedWriteLeavesBytesIdentical(t *testing.T) {
	boom := errors.New("disk full")
	t.Run("second write of a supersede", func(t *testing.T) {
		root := curateHome(t)
		before := tree(t, root)
		n := 0
		seamWrite(t, func(path string, content []byte) error {
			if n++; n == 2 {
				return boom
			}
			return store.AtomicWrite(path, content)
		})
		if _, err := SupersedeOne(root, curOld, curNew); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want the write error", err)
		}
		if n != 3 {
			t.Fatalf("writes = %d, want 3 (one done, one failed, one restored)", n)
		}
		wantTree(t, root, before)
	})
	t.Run("removal of an archive", func(t *testing.T) {
		root := curateHome(t)
		before := tree(t, root)
		n := 0
		seamRemove(t, func(path string) error {
			if n++; n == 1 {
				if _, err := os.Stat(filepath.Join(root, "_archive", "lesson", filepath.Base(path))); err != nil {
					t.Errorf("the original is removed before its copy exists: %v", err)
				}
				return boom
			}
			return os.Remove(path)
		})
		if _, err := ArchiveOne(root, curOld); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want the removal error", err)
		}
		wantTree(t, root, before)
	})
	t.Run("failed restore names the file", func(t *testing.T) {
		root := curateHome(t)
		n := 0
		seamWrite(t, func(path string, content []byte) error {
			if n++; n > 1 {
				return boom
			}
			return store.AtomicWrite(path, content)
		})
		_, err := SupersedeOne(root, curOld, curNew)
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "lessons/2026-01-01-new-way.md") {
			t.Fatalf("err = %v, want the file left modified", err)
		}
	})
}

// A failed commit or reindex keeps the change, says why, and logs one line.
func TestCurateKeepsChangeWhenGitOrIndexFails(t *testing.T) {
	cases := []struct {
		name, reason string
		setup        func(t *testing.T, root string)
	}{
		{"held index.lock", "index.lock", func(t *testing.T, root string) { writeText(t, root, ".git/index.lock", "") }},
		{"no repository", "not a git repository", func(t *testing.T, root string) {
			if err := os.RemoveAll(filepath.Join(root, ".git")); err != nil {
				t.Fatal(err)
			}
		}},
		{"broken index", "reindex", func(t *testing.T, root string) {
			if err := os.MkdirAll(filepath.Join(index.IndexPath(root), "in-the-way"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := curateHome(t)
			c.setup(t, root)
			ch, err := CiteOne(root, curOld)
			if err != nil {
				t.Fatal(err)
			}
			if ch.Committed || !strings.Contains(ch.Reason, c.reason) {
				t.Fatalf("change = committed %v, reason %q; want a reason naming %q", ch.Committed, ch.Reason, c.reason)
			}
			if got := recByID(t, root, curOld).Uses; got != 3 {
				t.Errorf("uses = %d, want the change kept", got)
			}
			if log := readRel(t, root, ".memory/runtime.log"); strings.Count(log, "\n") != 1 || !strings.Contains(log, "commit-failed") {
				t.Errorf("runtime log = %q, want one commit-failed line", log)
			}
		})
	}
}

func TestCurateRefusesWhileGitBusy(t *testing.T) {
	root := curateHome(t)
	ch, err := MarkReviewed(root, curOld)
	if err != nil {
		t.Fatal(err)
	}
	writeText(t, root, ".git/rebase-merge/head-name", "refs/heads/main\n")
	before := tree(t, root)
	for _, op := range curateOps {
		if _, err := op.run(root); !errors.Is(err, ErrGitBusy) {
			t.Errorf("%s: err = %v, want ErrGitBusy", op.action, err)
		}
	}
	if _, err := UndoChange(root, ch); !errors.Is(err, ErrGitBusy) {
		t.Errorf("undo: err = %v, want ErrGitBusy", err)
	}
	wantTree(t, root, before)
}

// --- interleavings -----------------------------------------------------------

// The stop hook commits everything without the store lock. Whether it runs
// between two file writes or right before our commit, the change is committed.
func TestCurateStopHookCommitsFirst(t *testing.T) {
	hook := func(t *testing.T, root string) {
		t.Helper()
		if n, err := sync.CommitAll(root, "mem: hook stop", sync.Options{}); err != nil || n == 0 {
			t.Errorf("CommitAll = %d, %v", n, err)
		}
	}
	for _, c := range []struct {
		name        string
		early, late bool
		subject     string
	}{
		{"between the writes", true, false, "archive(global): " + curOld},
		{"before the commit", false, true, "mem: hook stop"},
		{"both", true, true, "mem: hook stop"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := curateHome(t)
			seamRemove(t, func(path string) error {
				if c.early {
					hook(t, root)
				}
				err := os.Remove(path)
				if c.late {
					hook(t, root)
				}
				return err
			})
			ch, err := ArchiveOne(root, curOld)
			if err != nil || !ch.Committed || ch.Reason != "" {
				t.Fatalf("archive = %+v, %v; want committed", ch, err)
			}
			if got := strings.TrimSpace(gitRun(t, root, "log", "-1", "--format=%s")); got != c.subject {
				t.Errorf("last commit = %q, want %q", got, c.subject)
			}
			if st := gitRun(t, root, "status", "--porcelain"); st != "" {
				t.Errorf("status = %q, want everything committed", st)
			}
		})
	}
}

// A reader that scanned before the action touches afterwards: the action
// stands, and undo still works after the touch.
func TestStaleTouchAfterCuration(t *testing.T) {
	for _, op := range curateOps {
		t.Run(op.action, func(t *testing.T) {
			root := curateHome(t)
			original := tree(t, root)
			stale := []store.Record{recByID(t, root, curOld), recByID(t, root, curNew)}
			ch, err := op.run(root)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Touch(root, stale); err != nil {
				t.Fatalf("touch: %v", err)
			}
			for _, f := range ch.Files {
				if f.After == nil {
					if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f.Rel))); !os.IsNotExist(err) {
						t.Fatalf("touch resurrected %s", f.Rel)
					}
				} else if !sameButLastUsed([]byte(readRel(t, root, f.Rel)), f.After) {
					t.Fatalf("touch reverted %s", f.Rel)
				}
			}

			if _, err := UndoChange(root, ch); err != nil {
				t.Fatalf("undo after a touch: %v", err)
			}
			for _, f := range ch.Files {
				if f.Before == nil {
					continue
				}
				want := original[f.Rel]
				if f.After != nil { // it was live, so the touch reached it
					want = strings.Replace(want, "last_used: 2026-01-01", "last_used: "+today(), 1)
				}
				if got := readRel(t, root, f.Rel); got != want {
					t.Errorf("undo of %s:\n got %q\nwant %q", f.Rel, got, want)
				}
			}
		})
	}
}

func TestUndoRefusedAfterRealEdit(t *testing.T) {
	for _, op := range curateOps {
		t.Run(op.action, func(t *testing.T) {
			root := curateHome(t)
			ch, err := op.run(root)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range ch.Files {
				if f.After != nil {
					writeText(t, root, f.Rel, string(f.After)+"a real edit\n")
					break
				}
			}
			before := tree(t, root)
			if _, err := UndoChange(root, ch); !errors.Is(err, ErrChanged) {
				t.Fatalf("err = %v, want ErrChanged", err)
			}
			wantTree(t, root, before)
		})
	}
}

// After an archive the same content can be added again under the same id;
// undoing the archive would then duplicate it.
func TestUndoArchiveRefusesDuplicateID(t *testing.T) {
	root := curateHome(t)
	ch, err := ArchiveOne(root, curOld)
	if err != nil {
		t.Fatal(err)
	}
	writeRecFile(t, root, "lesson", curOld, "written again", "old body\n", nil)
	if _, err := UndoChange(root, ch); !errors.Is(err, ErrChanged) {
		t.Fatalf("err = %v, want ErrChanged", err)
	}
}

func TestConcurrentCitesLoseNothing(t *testing.T) {
	root := curateHome(t)
	const n = 8
	var wg stdsync.WaitGroup
	for range n {
		wg.Go(func() {
			if ch, err := CiteOne(root, curOld); err != nil || !ch.Committed {
				t.Errorf("cite = %+v, %v", ch, err)
			}
		})
	}
	wg.Wait()
	if got := recByID(t, root, curOld).Uses; got != 2+n {
		t.Fatalf("uses = %d, want %d", got, 2+n)
	}
}

// --- Touch and the lock ------------------------------------------------------

func TestTouchGivesUpOnHeldLock(t *testing.T) {
	root := curateHome(t)
	before := tree(t, root)
	rec := recByID(t, root, curOld)
	if err := store.WithLock(root, func() error {
		n, err := Touch(root, []store.Record{rec})
		if n != 0 || err != nil {
			t.Errorf("touch under a held lock = %d, %v; want 0, nil", n, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantTree(t, root, before)
	if log := readRel(t, root, ".memory/runtime.log"); strings.Count(log, "\n") != 1 || !strings.Contains(log, "touch-skipped") {
		t.Fatalf("runtime log = %q, want one touch-skipped line", log)
	}
}

func TestTouchTakesNoLockWhenNothingIsDue(t *testing.T) {
	root := copyHome(t)
	rec := recByID(t, root, "lesson.bbbb0001")
	rec.Front["last_used"] = today()
	if n, err := Touch(root, []store.Record{rec}); n != 0 || err != nil {
		t.Fatalf("touch = %d, %v; want 0, nil", n, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".memory")); !os.IsNotExist(err) {
		t.Fatalf("a no-op touch opened the lock file (stat: %v)", err)
	}
}

// --- editFront ---------------------------------------------------------------

func TestEditFront(t *testing.T) {
	cases := []struct {
		name, in string
		set      codec.Frontmatter
		want     string // "" = refused
	}{
		{"replace", "---\nid: a\nscope: x\n---\nb\n", codec.Frontmatter{"scope": "y"}, "---\nid: a\nscope: y\n---\nb\n"},
		{"insert known key in order", "---\nid: a\nstatus: active\nzeta: 1\n---\nb", codec.Frontmatter{"uses": 3}, "---\nid: a\nuses: 3\nstatus: active\nzeta: 1\n---\nb"},
		{"insert extra key by name", "---\nid: a\nalpha: 1\nzeta: 1\n---\n", codec.Frontmatter{"reviewed_at": "2026-01-02"}, "---\nid: a\nalpha: 1\nreviewed_at: 2026-01-02\nzeta: 1\n---\n"},
		{"replace a block list", "---\nid: a\nsupersedes:\n- one\n- two\nscope: x\n---\n", codec.Frontmatter{"supersedes": "b"}, "---\nid: a\nsupersedes: b\nscope: x\n---\n"},
		{"insert after a block list", "---\nid: a\nevidence:\n- one\n- two\n# note\n---\n", codec.Frontmatter{"status": "archived"}, "---\nid: a\nevidence:\n- one\n- two\n# note\nstatus: archived\n---\n"},
		{"repeated key", "---\nid: a\nscope: x\nscope: y\n---\n", codec.Frontmatter{"scope": "z"}, "---\nid: a\nscope: x\nscope: z\n---\n"},
		{"remove", "---\nid: a\nlast_used: x\nscope: y\n---\n", codec.Frontmatter{"last_used": nil}, "---\nid: a\nscope: y\n---\n"},
		{"CRLF", "---\r\nid: a\r\nscope: x\r\n---\r\nb\r\n", codec.Frontmatter{"scope": "y", "uses": 1}, "---\r\nid: a\r\nscope: y\r\nuses: 1\r\n---\r\nb\r\n"},
		{"body that looks like front-matter", "---\nid: a\n---\nscope: x\n---\n", codec.Frontmatter{"scope": "y"}, "---\nid: a\nscope: y\n---\nscope: x\n---\n"},
		{"newline in the value", "---\nid: a\n---\n", codec.Frontmatter{"scope": "y\nstatus: archived"}, ""},
		{"no front-matter", "plain\n", codec.Frontmatter{"scope": "y"}, ""},
	}
	for _, c := range cases {
		got, err := editFront([]byte(c.in), c.set)
		if c.want == "" {
			if err == nil {
				t.Errorf("%s: accepted: %q", c.name, got)
			}
			continue
		}
		if err != nil || string(got) != c.want {
			t.Errorf("%s:\n got %q (%v)\nwant %q", c.name, got, err, c.want)
		}
	}
}

// A cloned store may track symlinks. Writing through one would put the text of
// a record, chosen by whoever wrote it, anywhere the user can write.
func TestWritesNeverFollowSymlinksOutOfTheHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges")
	}
	for name, plant := range map[string]func(t *testing.T, root, outside string){
		"archive layer": func(t *testing.T, root, outside string) {
			if err := os.MkdirAll(filepath.Join(root, "_archive"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(root, "_archive", "lesson")); err != nil {
				t.Fatal(err)
			}
		},
		"archive root": func(t *testing.T, root, outside string) {
			if err := os.Symlink(outside, filepath.Join(root, "_archive")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		for op, archive := range map[string]func(root string) error{
			"ArchiveOne": func(root string) error { _, err := ArchiveOne(root, curOld); return err },
			"Archive":    func(root string) error { _, err := Archive(root, ArchiveOptions{Threshold: 1e9}); return err },
		} {
			t.Run(name+"/"+op, func(t *testing.T) {
				root, outside := curateHome(t), t.TempDir()
				_ = os.RemoveAll(filepath.Join(root, "_archive"))
				plant(t, root, outside)
				before := readRel(t, root, "lessons/"+filepath.Base(pathOf(t, root, curOld)))
				if err := archive(root); !errors.Is(err, ErrInvalid) {
					t.Errorf("err = %v, want ErrInvalid", err)
				}
				var leaked []string
				_ = filepath.WalkDir(outside, func(p string, d os.DirEntry, _ error) error {
					if !d.IsDir() {
						leaked = append(leaked, p)
					}
					return nil
				})
				if len(leaked) > 0 {
					t.Errorf("wrote outside the home: %v", leaked)
				}
				if after := readRel(t, root, "lessons/"+filepath.Base(pathOf(t, root, curOld))); after != before {
					t.Errorf("record changed by a refused archive")
				}
			})
		}
	}
	t.Run("symlinked record", func(t *testing.T) {
		root := curateHome(t)
		path := pathOf(t, root, curOld)
		target := filepath.Join(t.TempDir(), "elsewhere.md")
		if err := os.Rename(path, target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		// The scan does not read through the link, so there is no such record.
		for _, op := range curateOps {
			if _, err := op.run(root); !errors.Is(err, ErrNotFound) {
				t.Errorf("%s: err = %v, want ErrNotFound", op.action, err)
			}
		}
		if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("the link was replaced")
		}
		if after, err := os.ReadFile(target); err != nil || string(after) != string(before) {
			t.Errorf("the file outside the home changed (%v)", err)
		}
	})
}

func pathOf(t *testing.T, root, id string) string {
	t.Helper()
	recs, err := store.Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.ID == id {
			return r.Path
		}
	}
	t.Fatalf("no record %s", id)
	return ""
}
