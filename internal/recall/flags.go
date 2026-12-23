package recall

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

const (
	overInjectedMinRecalls = 50
	overInjectedShare      = 0.20
	neverInjectedMinDays   = 30
	reviewValidDays        = 90
)

// Flag is one record worth reviewing: every reason that applies and the
// actions recommended for them.
type Flag struct {
	ID                   string
	Reasons, Recommended []string
}

// reasonRules lists the reasons in priority order with their recommendations.
var reasonRules = []struct {
	name        string
	recommended []string
}{
	{"expired", []string{"archive"}},
	{"over_injected", []string{"supersede", "archive"}},
	{"never_injected", []string{"archive"}},
	{"no_evidence", []string{"keep"}},
}

// evidenceRe matches an Evidence section: a heading, a bold label or an
// "Evidence:" line.
var evidenceRe = regexp.MustCompile(`(?im)^[ \t]*(?:[-*+][ \t]+)?(?:#{1,6}[ \t]+(?:\*\*)?evidence\b|\*\*evidence\b|evidence[ \t]*:)`)

// Flags returns one flag per active record that has a reason, ordered by its
// highest-priority reason, then by share (highest first). st must come from
// l.Stats. A flag whose only reason is no_evidence is included; callers that
// build a default queue filter it out.
//
// A review (reviewed_at) less than 90 days old suppresses the record, except
// that expired is suppressed only when the review was on or after the expiry.
func Flags(recs []store.Record, l *Log, st Stats, now time.Time) []Flag {
	today := dayOf(now)
	logCovers := !l.First.IsZero() && daysBetween(dayOf(l.First.In(now.Location())), today) >= neverInjectedMinDays
	injected := map[string]bool{}
	for _, e := range l.Entries {
		for _, id := range e.IDs {
			injected[id] = true
		}
	}

	type ranked struct {
		flag  Flag
		rank  int
		share float64
	}
	var found []ranked
	for _, r := range recs {
		if r.ID == "" || r.Status != "active" {
			continue
		}
		reviewedAt, reviewed := frontDate(r, "reviewed_at")
		recent := reviewed && daysBetween(reviewedAt, today) < reviewValidDays
		expiry, hasExpiry := civilDate(r.Expires)
		created, hasCreated := civilDate(r.Created)
		share := st.Records[r.ID].Share

		applies := []bool{
			hasExpiry && expiry.Before(today) && !(recent && !reviewedAt.Before(expiry)),
			!recent && r.Layer != "rule" && st.Recalls >= overInjectedMinRecalls && share >= overInjectedShare,
			!recent && (r.Layer == "lesson" || r.Layer == "decision" || r.Layer == "handoff") &&
				hasCreated && daysBetween(created, today) >= neverInjectedMinDays &&
				logCovers && !injected[r.ID] &&
				r.Sensitivity != "quarantine" && !domain.IsPrivate(r), // the hooks never select these
			!recent && lacksEvidence(r),
		}
		item := ranked{flag: Flag{ID: r.ID}, share: share}
		for i, rule := range reasonRules {
			if !applies[i] {
				continue
			}
			if len(item.flag.Reasons) == 0 {
				item.rank = i
			}
			item.flag.Reasons = append(item.flag.Reasons, rule.name)
			for _, action := range rule.recommended {
				if !slices.Contains(item.flag.Recommended, action) {
					item.flag.Recommended = append(item.flag.Recommended, action)
				}
			}
		}
		if len(item.flag.Reasons) > 0 {
			found = append(found, item)
		}
	}
	slices.SortStableFunc(found, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(b.share, a.share), cmp.Compare(a.flag.ID, b.flag.ID))
	})
	out := make([]Flag, len(found))
	for i, item := range found {
		out[i] = item.flag
	}
	return out
}

// lacksEvidence reports a stated confidence below 1.0 with neither an evidence
// field nor an Evidence section. An absent or unreadable confidence is not
// flagged, matching the warning of mem verify.
func lacksEvidence(r store.Record) bool {
	var confidence float64
	switch v := r.Front["confidence"].(type) {
	case float64:
		confidence = v
	case int:
		confidence = float64(v)
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return false
		}
		confidence = f
	default:
		return false
	}
	return confidence < 1.0 && !hasEvidenceField(r.Front["evidence"]) && !evidenceRe.MatchString(r.Body)
}

func hasEvidenceField(v any) bool {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x) != ""
	case []string:
		return slices.ContainsFunc(x, func(s string) bool { return strings.TrimSpace(s) != "" })
	case []any:
		return slices.ContainsFunc(x, hasEvidenceField)
	}
	return false
}

func frontDate(r store.Record, key string) (time.Time, bool) {
	s, _ := r.Front[key].(string)
	return civilDate(s)
}

// civilDate reads the leading YYYY-MM-DD of a front-matter value; "none", ""
// and unreadable values are no date.
func civilDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if len(s) > 10 {
		s = s[:10]
	}
	d, err := time.Parse("2006-01-02", s)
	return d, err == nil
}

// dayOf is the calendar date of t, comparable with civilDate results.
func dayOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func daysBetween(from, to time.Time) int { return int(to.Sub(from) / (24 * time.Hour)) }
