// Lifecycle operations beyond add: supersede, cite, review (the only
// quarantine exit) and touch — the Python cmd_supersede / cmd_cite /
// cmd_review / cmd_touch ports. Read-modify-write cycles run under the
// store's flock; every mutation rebuilds the derived index and reports
// failures instead of swallowing them.
package domain

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/codec"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

// Supersede marks oldID as superseded by newID (status, superseded_by and,
// when unset, valid_to) and points newID's supersedes field at it unless that
// field already names another record. Both ids must exist exactly. The records
// are read under the lock, so a concurrent write is never reverted.
func Supersede(root, oldID, newID string) error {
	return store.WithLock(root, func() error {
		recs, err := store.Scan(root)
		if err != nil {
			return fmt.Errorf("domain: supersede: %w", err)
		}
		byID := make(map[string]store.Record, len(recs))
		for _, r := range recs {
			byID[r.ID] = r
		}
		old, okOld := byID[oldID]
		new, okNew := byID[newID]
		missing := "new"
		if !okOld {
			missing = "old"
		}
		if !okOld || !okNew {
			return errf(1, "ไม่พบ %s record", missing)
		}
		if frontEmpty(new.Front, "supersedes") {
			newFM := cloneFront(new.Front)
			newFM["supersedes"] = old.ID
			if rerr := rewriteRecord(new.Path, new.Body, newFM); rerr != nil {
				return fmt.Errorf("domain: supersede: rewrite %s: %w", new.ID, rerr)
			}
		}
		oldFM := cloneFront(old.Front)
		for k, v := range supersededFields(old.Front, new.ID) {
			oldFM[k] = v
		}
		if rerr := rewriteRecord(old.Path, old.Body, oldFM); rerr != nil {
			return fmt.Errorf("domain: supersede: rewrite %s: %w", old.ID, rerr)
		}
		if rerr := ReindexRoot(root); rerr != nil {
			return fmt.Errorf("domain: supersede %s -> %s persisted but reindex failed: %w", old.ID, new.ID, rerr)
		}
		return nil
	})
}

// supersededFields returns the front-matter updates that mark a record as
// replaced by newID. An existing valid_to is kept.
func supersededFields(old codec.Frontmatter, newID string) codec.Frontmatter {
	set := codec.Frontmatter{"status": "superseded", "superseded_by": newID}
	if frontEmpty(old, "valid_to") {
		set["valid_to"] = today()
	}
	return set
}

// frontEmpty reports whether key is absent or blank ("key:" parses as an empty
// list).
func frontEmpty(fm codec.Frontmatter, key string) bool {
	switch v := fm[key].(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []string:
		return len(v) == 0
	}
	return false
}

// Cite records one real use of the record matching id (exact id or unique
// prefix): uses += 1 and last bumped to today, under the store flock so
// concurrent hooks/MCP calls cannot lose an update (Python M4). It returns
// the full id of the matched record.
func Cite(root, id string) (string, error) {
	var fullID string
	err := store.WithLock(root, func() error {
		recs, err := store.Scan(root)
		if err != nil {
			return fmt.Errorf("domain: cite: %w", err)
		}
		var matches []store.Record
		for _, r := range recs {
			if r.ID == id || strings.HasPrefix(r.ID, id) {
				matches = append(matches, r)
			}
		}
		if len(matches) != 1 {
			return errf(1, "id ไม่ชัด: ตรง %d records ('%s')", len(matches), id)
		}
		r := matches[0]
		m := cloneFront(r.Front)
		m["uses"] = r.Uses + 1
		m["last_used"] = today()
		if rerr := rewriteRecord(r.Path, r.Body, m); rerr != nil {
			return fmt.Errorf("domain: cite %s: %w", r.ID, rerr)
		}
		if rerr := ReindexRoot(root); rerr != nil {
			return errf(1, "reindex พังหลัง cite: %s", clipRunes(rerr.Error(), 160))
		}
		fullID = r.ID
		return nil
	})
	return fullID, err
}

// observedCap is the schema cap on the observed field (SIM field defaults).
const observedCap = 200

// Outcome records the measured outcome of using one record (v0.3 SIM batch,
// arXiv:2611.18856 — the "observed" half of predicted-vs-observed): it
// writes the joined fixed/missed/note summary into the observed front-matter
// field and bumps last_used, deliberately WITHOUT touching uses — citing the
// record as a decision input (Cite) and measuring what happened (Outcome)
// are different signals. At least one of fixed/missed/note is required; the
// id resolves by exact id or unique prefix like Cite. Like Review, the write
// is followed by a local commit so the measurement survives.
func Outcome(root, id, fixed, missed, note string) (string, string, error) {
	if strings.TrimSpace(fixed) == "" && strings.TrimSpace(missed) == "" && strings.TrimSpace(note) == "" {
		return "", "", errf(2, "outcome ต้องมี --fixed/--missed/--note อย่างน้อยหนึ่งตัว (observed ว่างไม่ได้)")
	}
	var parts []string
	if s := strings.TrimSpace(fixed); s != "" {
		parts = append(parts, "fixed: "+s)
	}
	if s := strings.TrimSpace(missed); s != "" {
		parts = append(parts, "missed: "+s)
	}
	if s := strings.TrimSpace(note); s != "" {
		parts = append(parts, "note: "+s)
	}
	observed := strings.Join(parts, "; ")
	if n := rlen(observed); n > observedCap {
		return "", "", errf(1, "observed ยาว %d ตัวอักษร เกิน cap %d — สรุปให้สั้นลง (แยก note ละเอียดไว้ที่ evidence หรือ body)", n, observedCap)
	}

	var fullID string
	err := store.WithLock(root, func() error {
		recs, err := store.Scan(root)
		if err != nil {
			return fmt.Errorf("domain: outcome: %w", err)
		}
		var matches []store.Record
		for _, r := range recs {
			if r.ID == id || strings.HasPrefix(r.ID, id) {
				matches = append(matches, r)
			}
		}
		if len(matches) != 1 {
			return errf(1, "id ไม่ชัด: ตรง %d records ('%s')", len(matches), id)
		}
		r := matches[0]
		m := cloneFront(r.Front)
		m["observed"] = observed
		m["last_used"] = today()
		if rerr := rewriteRecord(r.Path, r.Body, m); rerr != nil {
			return fmt.Errorf("domain: outcome %s: %w", r.ID, rerr)
		}
		if rerr := ReindexRoot(root); rerr != nil {
			return fmt.Errorf("domain: outcome %s persisted but reindex failed: %w", r.ID, rerr)
		}
		if cerr := store.CommitPath(root, r.Rel, fmt.Sprintf("outcome(%s): record observed result %s", r.Scope, r.ID)); cerr != nil {
			return fmt.Errorf("domain: outcome %s persisted but commit failed: %w", r.ID, cerr)
		}
		fullID = r.ID
		return nil
	})
	return fullID, observed, err
}

// Review is the single quarantine exit (Python cmd_review): it flips
// sensitivity quarantine -> internal, appends the screening evidence to the
// record so the audit trace travels with it, rewrites, reindexes and
// commits locally for durability. Evidence is required; a non-quarantine
// record cannot be "reviewed".
func Review(root, id string, evidence []string) error {
	if len(evidence) == 0 {
		return errf(1, `review ต้องมี --evidence "reviewed: <หมายเหตุ>"`)
	}
	return store.WithLock(root, func() error {
		recs, err := store.Scan(root)
		if err != nil {
			return fmt.Errorf("domain: review: %w", err)
		}
		var matches []store.Record
		for _, r := range recs {
			if strings.HasPrefix(r.ID, id) {
				matches = append(matches, r)
			}
		}
		if len(matches) != 1 {
			return errf(1, "id ไม่ชัด: ตรง %d records ('%s')", len(matches), id)
		}
		r := matches[0]
		if r.Sensitivity != "quarantine" {
			return errf(1, "%s ไม่ได้อยู่ใน quarantine (sensitivity=%s)", r.ID, r.Sensitivity)
		}
		m := cloneFront(r.Front)
		m["sensitivity"] = "internal"
		var ev []string
		if existing, ok := r.Front["evidence"].([]string); ok {
			for _, e := range existing {
				if e != "" {
					ev = append(ev, e)
				}
			}
		}
		for _, e := range evidence {
			if e != "" {
				ev = append(ev, e)
			}
		}
		m["evidence"] = ev
		if rerr := rewriteRecord(r.Path, r.Body, m); rerr != nil {
			return fmt.Errorf("domain: review %s: %w", r.ID, rerr)
		}
		if rerr := ReindexRoot(root); rerr != nil {
			return fmt.Errorf("domain: review %s persisted but reindex failed: %w", r.ID, rerr)
		}
		if cerr := store.CommitPath(root, r.Rel, fmt.Sprintf("review(%s): unquarantine %s", r.Scope, r.ID)); cerr != nil {
			return fmt.Errorf("domain: review %s persisted but commit failed: %w", r.ID, cerr)
		}
		return nil
	})
}

// touchLockWait bounds how long a Touch waits for the store lock. Touching is
// a side effect of a read, so it gives up rather than delay the user's prompt.
const touchLockWait = 100 * time.Millisecond

// Touch bumps last_used to today for every record whose last_used differs
// (the cmd_context rotation side effect and cmd_touch over a record set).
// It returns how many records were rewritten. Like the baseline it is a pure
// front-matter write: the derived index is not rebuilt here, so a touch never
// changes which retrieval ranks exist.
//
// recs may be stale. Each file is read again under the store lock and only its
// last_used changes; a file that is gone or now holds another record is
// skipped. When the lock stays held the whole touch is skipped with one
// runtime-log line, and that is not an error.
func Touch(root string, recs []store.Record) (int, error) {
	var due []store.Record
	for _, r := range recs {
		if strField(r.Front, "last_used") != today() {
			due = append(due, r)
		}
	}
	if len(due) == 0 {
		return 0, nil
	}
	n := 0
	locked, err := store.TryWithLock(root, touchLockWait, func() error {
		for _, r := range due {
			touched, terr := touchFile(r.Path, r.ID)
			if terr != nil {
				return fmt.Errorf("domain: touch %s: %w", r.ID, terr)
			}
			if touched {
				n++
			}
		}
		return nil
	})
	if err == nil && !locked {
		// A failure to log is dropped: nothing was lost but a last_used date.
		_ = store.LogRuntime(root, fmt.Sprintf("%s\ttouch-skipped\t%d records\tstore lock held for %s",
			timeNow().Format(time.RFC3339), len(due), touchLockWait))
	}
	return n, err
}

// touchFile sets last_used to today in the file at path if it still holds
// record id. The caller owns the lock.
func touchFile(path, id string) (bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	fm, _, err := codec.ParseFront(string(raw))
	if err != nil {
		return false, err
	}
	if len(fm) == 0 || strField(fm, "id") != id || strField(fm, "last_used") == today() {
		return false, nil
	}
	next, err := editFront(raw, codec.Frontmatter{"last_used": today()})
	if err != nil {
		return false, err
	}
	return true, store.AtomicWrite(path, next)
}

// evidenceStrings views a front-matter evidence entry as a clean string
// list (missing / malformed → nil).
func evidenceStrings(fm codec.Frontmatter) []string {
	ev, _ := fm["evidence"].([]string)
	out := make([]string, 0, len(ev))
	for _, e := range ev {
		if e != "" {
			out = append(out, e)
		}
	}
	return out
}
