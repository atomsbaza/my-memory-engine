// Curation: the one-key decisions a person makes about one existing record
// (keep, cite, archive, change scope, supersede) and their undo.
//
// Every operation is one read-modify-write cycle under the store lock: fresh
// scan, plan, write all files or none, then reindex and make one local commit.
// Records are edited line by line instead of re-dumped, so a decision never
// rewrites front-matter it is not about.
package domain

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/codec"
	"github.com/atomsbaza/my-memory-engine/internal/schema"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

// FileChange is the state of one file before and after a change.
type FileChange struct {
	Rel    string // slash-separated, relative to the memory root
	Before []byte // nil when the file did not exist
	After  []byte // nil when the file no longer exists
}

// Change describes one applied curation. It carries everything UndoChange
// needs. Committed==false is not an error: the files are written, and Reason
// says why git does not have them yet.
type Change struct {
	ID, Action string
	Files      []FileChange
	Committed  bool
	Reason     string // why Committed is false
}

// Refusals of the curation operations; match them with errors.Is. A refused
// operation has written nothing.
var (
	ErrChanged  = errors.New("record เปลี่ยนไปแล้วหลังการกระทำนี้")
	ErrNotFound = errors.New("ไม่พบ record")
	ErrInvalid  = errors.New("ทำรายการนี้ไม่ได้")
	ErrGitBusy  = store.ErrGitBusy
)

// curateWrite and curateRemove are fault-injection points for tests.
var (
	curateWrite  = store.AtomicWrite
	curateRemove = os.Remove
)

// SetScope moves one active record to another scope. The id stays the same.
func SetScope(root, id, scope string) (Change, error) {
	return curateOne(root, id, "scope", " -> "+scope, func(r store.Record) (codec.Frontmatter, error) {
		if r.Scope == scope {
			return nil, fmt.Errorf("%w: %s อยู่ใน scope %q อยู่แล้ว", ErrInvalid, id, scope)
		}
		return codec.Frontmatter{"scope": scope}, nil
	})
}

// MarkReviewed records the decision to keep a record: reviewed_at = today.
func MarkReviewed(root, id string) (Change, error) {
	return curateOne(root, id, "keep", "", func(store.Record) (codec.Frontmatter, error) {
		return codec.Frontmatter{"reviewed_at": today()}, nil
	})
}

// CiteOne records one real use of a record: uses+1, last_used and reviewed_at.
// Unlike Cite it takes an exact id and commits.
func CiteOne(root, id string) (Change, error) {
	return curateOne(root, id, "cite", "", func(r store.Record) (codec.Frontmatter, error) {
		return codec.Frontmatter{"uses": r.Uses + 1, "last_used": today(), "reviewed_at": today()}, nil
	})
}

// ArchiveOne moves one active record into _archive/<layer>/, where the scanner
// no longer sees it.
func ArchiveOne(root, id string) (Change, error) {
	return curate(root, id, "archive", func(c *curation) (string, error) {
		r, err := c.active(id)
		if err != nil {
			return "", err
		}
		before, after, err := c.edit(r, codec.Frontmatter{"status": "archived", "archived_at": today()})
		if err != nil {
			return "", err
		}
		dest := uniquePath(filepath.Join(root, "_archive", r.Layer, filepath.Base(r.Path)))
		rel, err := filepath.Rel(root, dest)
		if err != nil {
			return "", err
		}
		// The layer comes from the file and is part of the path.
		if !strings.HasPrefix(filepath.ToSlash(rel), "_archive/") {
			return "", fmt.Errorf("%w: layer %q", ErrInvalid, r.Layer)
		}
		c.files = []FileChange{
			{Rel: filepath.ToSlash(rel), After: after},
			{Rel: r.Rel, Before: before},
		}
		return fmt.Sprintf("archive(%s): %s", r.Scope, id), nil
	})
}

// SupersedeOne marks oldID as replaced by newID. Both must be active.
func SupersedeOne(root, oldID, newID string) (Change, error) {
	return curate(root, oldID, "supersede", func(c *curation) (string, error) {
		if oldID == newID {
			return "", fmt.Errorf("%w: %s แทนที่ตัวเองไม่ได้", ErrInvalid, oldID)
		}
		old, err := c.active(oldID)
		if err != nil {
			return "", err
		}
		repl, err := c.active(newID)
		if err != nil {
			return "", err
		}
		if frontEmpty(repl.Front, "supersedes") {
			if err := c.change(repl, codec.Frontmatter{"supersedes": oldID}); err != nil {
				return "", err
			}
		}
		if err := c.change(old, supersededFields(old.Front, newID)); err != nil {
			return "", err
		}
		return fmt.Sprintf("supersede(%s): %s -> %s", old.Scope, oldID, newID), nil
	})
}

// UndoChange restores the files of c. It refuses with ErrChanged when any of
// them differs from what c left behind; last_used is exempt, because reads
// bump it, and keeps its current value. The result describes the undo itself.
func UndoChange(root string, c Change) (Change, error) {
	return curate(root, c.ID, c.Action, func(cur *curation) (string, error) {
		if len(c.Files) == 0 {
			return "", fmt.Errorf("%w: ไม่มีอะไรให้ undo", ErrInvalid)
		}
		restored := map[string]bool{}
		for _, f := range c.Files {
			if !filepath.IsLocal(filepath.FromSlash(f.Rel)) {
				return "", fmt.Errorf("%w: path อยู่นอก memory home", ErrInvalid)
			}
			now, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.Rel)))
			if errors.Is(err, os.ErrNotExist) {
				now = nil
			} else if err != nil {
				return "", err
			}
			if !sameButLastUsed(now, f.After) {
				return "", fmt.Errorf("%w: %s", ErrChanged, f.Rel)
			}
			target := f.Before
			if now != nil && target != nil {
				if target, err = withLastUsedOf(target, now); err != nil {
					return "", err
				}
			}
			if now == nil && target != nil {
				restored[f.Rel] = true
			}
			cur.files = append(cur.files, FileChange{Rel: f.Rel, Before: now, After: target})
		}
		// A file that comes back must not duplicate an id written since.
		if len(restored) > 0 {
			for _, r := range cur.recs {
				if r.ID == c.ID {
					return "", fmt.Errorf("%w: %s มีอยู่แล้วที่ %s", ErrChanged, c.ID, r.Rel)
				}
			}
		}
		return fmt.Sprintf("undo: %s %s", c.Action, c.ID), nil
	})
}

// curation is the state of one operation while the store lock is held.
type curation struct {
	root  string
	sch   schema.Schema
	recs  []store.Record
	files []FileChange
}

// curate runs one operation: plan inspects the fresh scan, fills c.files and
// returns the commit message. Nothing is written when it fails.
func curate(root, id, action string, plan func(c *curation) (string, error)) (Change, error) {
	ch := Change{ID: id, Action: action}
	err := store.WithLock(root, func() error {
		if err := store.CheckGitBusy(root); err != nil {
			return err
		}
		c := &curation{root: root}
		var err error
		if c.sch, err = schema.LoadSchema(root); err != nil {
			return err
		}
		if c.recs, err = store.Scan(root); err != nil {
			return err
		}
		msg, err := plan(c)
		if err != nil {
			return err
		}
		for _, f := range c.files {
			if err := checkContained(root, f.Rel); err != nil {
				return err
			}
		}
		if err := applyFiles(root, c.files); err != nil {
			return err
		}
		ch.Files = c.files
		ch.Reason = settle(root, c.files, msg)
		ch.Committed = ch.Reason == ""
		return nil
	})
	if err != nil {
		return Change{}, fmt.Errorf("domain: %s %s: %w", action, id, err)
	}
	return ch, nil
}

// curateOne is curate for a front-matter edit of a single active record.
// detail is appended to the commit message.
func curateOne(root, id, action, detail string, fields func(store.Record) (codec.Frontmatter, error)) (Change, error) {
	return curate(root, id, action, func(c *curation) (string, error) {
		r, err := c.active(id)
		if err != nil {
			return "", err
		}
		set, err := fields(r)
		if err != nil {
			return "", err
		}
		if err := c.change(r, set); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s(%s): %s%s", action, r.Scope, id, detail), nil
	})
}

// active finds the one active record with exactly this id.
func (c *curation) active(id string) (store.Record, error) {
	var found []store.Record
	for _, r := range c.recs {
		if id != "" && r.ID == id {
			found = append(found, r)
		}
	}
	switch {
	case len(found) == 0:
		return store.Record{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	case len(found) > 1:
		return store.Record{}, fmt.Errorf("%w: id %s ซ้ำกัน %d ไฟล์", ErrInvalid, id, len(found))
	case found[0].Status != "active":
		return store.Record{}, fmt.Errorf("%w: %s ไม่ active (status=%s)", ErrInvalid, id, found[0].Status)
	}
	return found[0], nil
}

// change plans an in-place front-matter edit of r.
func (c *curation) change(r store.Record, set codec.Frontmatter) error {
	before, after, err := c.edit(r, set)
	if err != nil {
		return err
	}
	c.files = append(c.files, FileChange{Rel: r.Rel, Before: before, After: after})
	return nil
}

// edit returns the bytes of r's file before and after applying set, refusing
// an edit that would break the schema.
func (c *curation) edit(r store.Record, set codec.Frontmatter) (before, after []byte, err error) {
	if before, err = os.ReadFile(r.Path); err != nil {
		return nil, nil, err
	}
	if err := introducedViolation(&c.sch, r.Front, set); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if after, err = editFront(before, set); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return before, after, nil
}

// introducedViolation validates applying set to front, ignoring defects the
// record already has. The schema reports one violation at a time, so on a
// record that was already invalid only the edited fields are checked.
func introducedViolation(sch *schema.Schema, front, set codec.Frontmatter) error {
	next := cloneFront(front)
	for k, v := range set {
		next[k] = v
	}
	// Parsed front-matter holds numbers as strings; the schema wants numbers.
	err := sch.ValidateRecord(normalizeFront(next))
	if err == nil {
		return nil
	}
	if sch.ValidateRecord(normalizeFront(front)) == nil {
		return err
	}
	for k, v := range set {
		s := fmt.Sprint(v)
		switch k {
		case "scope":
			if !sch.ValidScopes.MatchString(s) {
				return fmt.Errorf("scope %q ไม่ตรงรูปแบบ %s", s, sch.ValidScopes)
			}
		case "status":
			if !sch.ValidStatuses[s] {
				return fmt.Errorf("status %q ไม่มีใน schema", s)
			}
		case "last_used", "archived_at":
			if !sch.DatePattern.MatchString(s) {
				return fmt.Errorf("%s %q ไม่ตรงรูปแบบ %s", k, s, sch.DatePattern)
			}
		}
	}
	return nil
}

// checkContained refuses a write target that is not a regular file inside the
// home once symlinks are resolved. A cloned store can track symlinks, and a
// write through one would put a record's text wherever the link points.
func checkContained(root, rel string) error {
	local := filepath.FromSlash(rel)
	if !filepath.IsLocal(local) {
		return fmt.Errorf("%w: path อยู่นอก memory home", ErrInvalid)
	}
	path := filepath.Join(root, local)
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s ไม่ใช่ไฟล์ปกติ (symlink?)", ErrInvalid, rel)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	home, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	// The deepest directory that exists decides where the file would land.
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			continue
		}
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return fmt.Errorf("%w: %s ชี้ไปที่ที่เปิดไม่ได้", ErrInvalid, rel)
		}
		inside, err := filepath.Rel(home, real)
		if err != nil || !filepath.IsLocal(inside) {
			return fmt.Errorf("%w: %s ชี้ออกนอก memory home", ErrInvalid, rel)
		}
		return nil
	}
}

// applyFiles brings every file to its After state, or none of them. Files are
// written before any is removed, so a crash in between leaves a duplicate and
// never a loss.
func applyFiles(root string, files []FileChange) error {
	put := func(rel string, content []byte) error {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if content == nil {
			return curateRemove(path)
		}
		return curateWrite(path, content)
	}
	ordered := slices.Clone(files)
	slices.SortStableFunc(ordered, func(a, b FileChange) int {
		return cmp.Compare(btoi(a.After == nil), btoi(b.After == nil))
	})
	for i, f := range ordered {
		err := put(f.Rel, f.After)
		if err == nil {
			continue
		}
		var left []string
		for _, done := range slices.Backward(ordered[:i]) {
			if rerr := put(done.Rel, done.Before); rerr != nil {
				left = append(left, done.Rel)
				err = errors.Join(err, rerr)
			}
		}
		if len(left) > 0 {
			return fmt.Errorf("เขียน %s ไม่สำเร็จ และคืนค่าเดิมไม่ได้ — ไฟล์ที่ถูกแก้ค้างไว้: %s: %w",
				f.Rel, strings.Join(left, ", "), err)
		}
		return fmt.Errorf("เขียน %s ไม่สำเร็จ (คืนค่าเดิมแล้ว): %w", f.Rel, err)
	}
	return nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// settle reindexes and commits files that are already on disk. Like the store
// it keeps the change when that fails: the reason is returned and one line
// goes to the runtime log.
func settle(root string, files []FileChange, msg string) string {
	rels := make([]string, len(files))
	for i, f := range files {
		rels[i] = f.Rel
	}
	err := ReindexRoot(root)
	if err == nil {
		err = store.CommitPaths(root, rels, msg)
	}
	if err == nil {
		return ""
	}
	reason := err.Error()
	line, _, _ := strings.Cut(reason, "\n")
	if lerr := store.LogRuntime(root, fmt.Sprintf("%s\tcommit-failed\t%s\t%s",
		timeNow().Format(time.RFC3339), strings.Join(rels, ","), clipRunes(line, 200))); lerr != nil {
		reason += "; " + lerr.Error()
	}
	return reason
}

// sameButLastUsed compares two file states, ignoring the last_used line. nil
// means the file does not exist.
func sameButLastUsed(a, b []byte) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if bytes.Equal(a, b) {
		return true
	}
	drop := codec.Frontmatter{"last_used": nil}
	x, errA := editFront(a, drop)
	y, errB := editFront(b, drop)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

// withLastUsedOf returns doc carrying the last_used value of current.
func withLastUsedOf(doc, current []byte) ([]byte, error) {
	fm, _, err := codec.ParseFront(string(current))
	if err != nil {
		return nil, err
	}
	set := codec.Frontmatter{"last_used": nil}
	if lu := strField(fm, "last_used"); lu != "" {
		set["last_used"] = lu
	}
	return editFront(doc, set)
}

// frontKeyRe is the codec's key line.
var frontKeyRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*:\s*(.*)$`)

// editFront sets the given scalar front-matter fields of a record file and
// leaves every other byte alone; a nil value removes the field. A new field
// goes where codec.DumpFront would put it. The result is parsed again, so a
// value that does not survive the round trip is an error and not a corrupt
// record.
func editFront(raw []byte, set codec.Frontmatter) ([]byte, error) {
	text := string(raw)
	front, body, err := codec.ParseFront(text)
	if err != nil {
		return nil, err
	}
	if len(front) == 0 {
		return nil, errors.New("ไฟล์ไม่มี front-matter")
	}

	// Locate the fields the way the parser does: "- item" lines belong to a
	// preceding key without a value.
	type field struct {
		key        string
		start, end int
	}
	lines := strings.Split(text, "\n")
	var fields []field
	closing, inList := 0, false
	for i := 1; i < len(lines) && closing == 0; i++ {
		stripped := strings.TrimSpace(lines[i])
		if inList && strings.HasPrefix(stripped, "- ") {
			fields[len(fields)-1].end = i + 1
			continue
		}
		if stripped == "---" && !inList {
			closing = i
			continue
		}
		inList = false
		if m := frontKeyRe.FindStringSubmatch(lines[i]); m != nil {
			fields = append(fields, field{m[1], i, i + 1})
			inList = strings.TrimSpace(m[2]) == ""
		}
	}

	eol := ""
	if strings.HasSuffix(lines[0], "\r") {
		eol = "\r"
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, compareFrontKeys)

	want := cloneFront(front)
	put := map[int][]string{} // line index -> lines inserted before it
	drop := map[int]bool{}
	for _, k := range keys {
		var last *field
		at := closing
		for i, f := range fields {
			if f.key == k {
				last = &fields[i]
				if set[k] == nil {
					for l := f.start; l < f.end; l++ {
						drop[l] = true
					}
				}
			}
			if at == closing && compareFrontKeys(f.key, k) > 0 {
				at = f.start
			}
		}
		if set[k] == nil {
			delete(want, k)
			continue
		}
		want[k] = fmt.Sprint(set[k])
		if last != nil {
			// Of repeated keys the parser keeps the last one.
			at = last.start
			for l := last.start; l < last.end; l++ {
				drop[l] = true
			}
		}
		// The codec owns the quoting rules.
		line := strings.Split(codec.DumpFront(codec.Frontmatter{k: set[k]}), "\n")[1]
		put[at] = append(put[at], line+eol)
	}

	out := make([]string, 0, len(lines)+len(set))
	for i, l := range lines {
		out = append(out, put[i]...)
		if !drop[i] {
			out = append(out, l)
		}
	}
	next := strings.Join(out, "\n")
	gotFront, gotBody, err := codec.ParseFront(next)
	if err != nil {
		return nil, err
	}
	if gotBody != body || !reflect.DeepEqual(gotFront, want) {
		return nil, errors.New("ค่านี้เขียนลง front-matter แล้วอ่านกลับไม่ตรงเดิม")
	}
	return []byte(next), nil
}

// compareFrontKeys orders keys like codec.DumpFront: the known keys in their
// fixed order, then the others by name.
func compareFrontKeys(a, b string) int {
	rank := func(k string) int {
		if i := slices.Index(codec.FRONT_ORDER, k); i >= 0 {
			return i
		}
		return len(codec.FRONT_ORDER)
	}
	return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a, b))
}
