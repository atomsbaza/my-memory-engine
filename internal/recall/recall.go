// Package recall reads the recall log (ops/recall-log.jsonl) and derives what
// the inspector shows from it: injection statistics, recent injections and
// the records worth reviewing. It only reads; it never writes to the home.
package recall

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
)

// maxLine bounds one log line; a longer one is counted as malformed.
const maxLine = 8 << 20

// Entry is one "inject" row of the log. Prompt is the logged excerpt and is
// untrusted, possibly private, text.
type Entry struct {
	Time   time.Time
	Event  string
	Agent  string
	Scope  string
	Prompt string
	IDs    []string
	Scores []float64
}

// Log is the parsed recall log. Entries are in file order and hold only
// "inject" rows; First is the earliest of their times. Rows of other types
// (cite, show, session_end, …) are ignored. Malformed counts the lines that
// could not be used.
type Log struct {
	Entries   []Entry
	Malformed int
	First     time.Time
}

type cached struct {
	size  int64
	mtime time.Time
	log   *Log // never handed out; callers get a clone
}

var (
	cacheMu sync.Mutex
	cache   = map[string]cached{}
)

// Load returns the recall log of the home at root. The file is parsed again
// only when its size or mtime changed. A missing log is an empty Log. The
// result belongs to the caller. Errors name the log relative to the home.
func Load(root string) (*Log, error) {
	path, err := filepath.Abs(filepath.Join(root, filepath.FromSlash(domain.RecallLogRel)))
	if err != nil {
		return nil, readError(err)
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()

	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		delete(cache, path)
		return &Log{}, nil
	}
	if err != nil {
		return nil, readError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, readError(errors.New("not a regular file"))
	}
	if c, ok := cache[path]; ok && c.size == info.Size() && c.mtime.Equal(info.ModTime()) {
		return c.log.clone(), nil
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, readError(err)
	}
	defer f.Close()
	if info, err = f.Stat(); err != nil {
		return nil, readError(err)
	}
	// Stop at the size the cache is keyed on: rows appended meanwhile change
	// the size and are picked up by the next Load.
	l, err := parse(io.LimitReader(f, info.Size()))
	if err != nil {
		return nil, readError(err)
	}
	cache[path] = cached{size: info.Size(), mtime: info.ModTime(), log: l}
	return l.clone(), nil
}

// readError drops the absolute path an *fs.PathError carries.
func readError(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return fmt.Errorf("recall: read %s: %w", domain.RecallLogRel, err)
}

func parse(r io.Reader) (*Log, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	l := &Log{}
	var line []byte
	tooLong := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !tooLong {
			if tooLong = len(line)+len(chunk) > maxLine+1; !tooLong {
				line = append(line, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if tooLong {
			l.Malformed++
		} else if len(bytes.TrimSpace(line)) > 0 {
			l.add(line)
		}
		line, tooLong = line[:0], false
		if err != nil {
			return l, nil
		}
	}
}

// add files one non-blank line: an entry, an ignored row type, or malformed.
func (l *Log) add(line []byte) {
	var row map[string]any
	if err := json.Unmarshal(line, &row); err != nil {
		l.Malformed++
		return
	}
	kind, ok := row["type"].(string)
	if !ok {
		l.Malformed++
		return
	}
	if kind != "inject" {
		return
	}
	e, ok := entryOf(row)
	if !ok {
		l.Malformed++
		return
	}
	l.Entries = append(l.Entries, e)
	if l.First.IsZero() || e.Time.Before(l.First) {
		l.First = e.Time
	}
}

// entryOf converts an inject row; false when the time is unusable or a field
// has the wrong type. Absent and null fields are left empty.
func entryOf(row map[string]any) (Entry, bool) {
	stamp, ok := row["t"].(string)
	if !ok {
		return Entry{}, false
	}
	at, ok := parseTime(stamp)
	if !ok {
		return Entry{}, false
	}
	e := Entry{Time: at}
	for key, dst := range map[string]*string{"event": &e.Event, "agent": &e.Agent, "scope": &e.Scope, "prompt_head": &e.Prompt} {
		if *dst, ok = optional[string](row[key]); !ok {
			return Entry{}, false
		}
	}
	if e.IDs, ok = list[string](row["ids"]); !ok {
		return Entry{}, false
	}
	if e.Scores, ok = list[float64](row["scores"]); !ok {
		return Entry{}, false
	}
	return e, true
}

func optional[T any](v any) (T, bool) {
	if v == nil {
		var zero T
		return zero, true
	}
	x, ok := v.(T)
	return x, ok
}

func list[T any](v any) ([]T, bool) {
	raw, ok := optional[[]any](v)
	if !ok || raw == nil {
		return nil, ok
	}
	out := make([]T, len(raw))
	for i, item := range raw {
		if out[i], ok = item.(T); !ok {
			return nil, false
		}
	}
	return out, true
}

// parseTime accepts RFC3339 and the zone-less or colon-less-offset forms of
// older writers; a time without a zone is local.
func parseTime(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func (e Entry) clone() Entry {
	e.IDs = slices.Clone(e.IDs)
	e.Scores = slices.Clone(e.Scores)
	return e
}

func cloneEntries(in []Entry) []Entry {
	out := make([]Entry, len(in))
	for i, e := range in {
		out[i] = e.clone()
	}
	return out
}

func (l *Log) clone() *Log {
	return &Log{Entries: cloneEntries(l.Entries), Malformed: l.Malformed, First: l.First}
}

// Sessions returns up to limit entries, newest first; limit <= 0 returns all.
// Rows with the same time keep the later-written one first.
func (l *Log) Sessions(limit int) []Entry {
	out := slices.Clone(l.Entries)
	slices.Reverse(out)
	slices.SortStableFunc(out, func(a, b Entry) int { return b.Time.Compare(a.Time) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return cloneEntries(out)
}
