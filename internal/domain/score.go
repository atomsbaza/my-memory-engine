// Scoring, expiry and tokenisation — the Python score()/Rec.expired()/
// Rec.half_life_days()/tokens()/jaccard()/core_text() ports. All length
// semantics are rune-based (Python len() over str).
package domain

import (
	"maps"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/codec"
	"github.com/atomsbaza/my-memory-engine/internal/schema"
	"github.com/atomsbaza/my-memory-engine/internal/store"
	"github.com/atomsbaza/my-memory-engine/internal/tok"
)

// DefaultScoring mirrors Python DEFAULT_SCORING — shipped neutral.
var DefaultScoring = schema.Scoring{
	WConf:         1.0,
	WRecency:      0.0,
	TauDays:       14,
	WUses:         0.0,
	ThresholdHook: 6.0,
}

// layerWeight mirrors Python LAYER_WEIGHT.
var layerWeight = map[string]float64{
	"rule": 6.0, "project": 4.0, "lesson": 3.0, "decision": 2.5,
	"handoff": 2.0, "knowledge": 1.0, "ops": 0.5,
}

// LayerWeight returns the base weight of a layer (1.0 when unknown).
func LayerWeight(layer string) float64 {
	if w, ok := layerWeight[layer]; ok {
		return w
	}
	return 1.0
}

// Tokens returns the distinct word tokens of s, lowercased and Thai-segmented.
func Tokens(s string) map[string]bool {
	toks := tok.Tokenize(s)
	out := make(map[string]bool, len(toks))
	for _, t := range toks {
		out[t] = true
	}
	return out
}

// Jaccard is |a∩b| / |a∪b|; empty sets score 0.
func Jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0.0
	}
	inter := 0
	for t := range a {
		if b[t] {
			inter++
		}
	}
	if inter == 0 {
		return 0.0
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

// CoreText is the duplicate-comparison text: the title plus body lines with
// Evidence/Source citations stripped (two records differing only in cited
// evidence are still one fact).
func CoreText(title, body string) string {
	var lines []string
	for _, l := range strings.Split(body, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "**Evidence.**") || strings.HasPrefix(t, "**Source.**") ||
			strings.HasPrefix(t, "_[source:") {
			continue
		}
		lines = append(lines, l)
	}
	return title + " " + strings.Join(lines, "\n")
}

// ---------------------------------------------------------------------------
// Expiry — Python norm_expires / Rec.expired
// ---------------------------------------------------------------------------

var expiresRelRe = regexp.MustCompile(`^\+?(\d{1,4})\s*([dwmy])$`)

var expiresUnitDays = map[string]int{"d": 1, "w": 7, "m": 30, "y": 365}

// NormExpires normalises an --expires value to "none" or an ISO date:
// none | YYYY-MM-DD | +21d | +2w | +3m are accepted, anything else is a
// loud usage error (relative forms resolve against today so the stored
// value stays sync-safe across machines).
func NormExpires(v string, now time.Time) (string, error) {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "" || s == "none" || s == "null" || s == "never" {
		return "none", nil
	}
	if m := expiresRelRe.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		days := n * expiresUnitDays[m[2]]
		return now.AddDate(0, 0, days).Format("2006-01-02"), nil
	}
	iso := clipRunes(s, 10)
	if _, err := time.Parse("2006-01-02", iso); err != nil {
		return "", errf(1, "--expires ต้องเป็น none | YYYY-MM-DD | +21d | +2w | +3m (ได้มา: %s)", v)
	}
	return iso, nil
}

// Expired reports whether rec's expires date is strictly before today.
// Unparsable values never expire (Python Rec.expired semantics: relative
// forms were already normalised at write time; garbage dates resolve false).
func Expired(rec store.Record) bool {
	e := strings.ToLower(strings.TrimSpace(rec.Expires))
	if e == "" || e == "none" || e == "null" {
		return false
	}
	d, err := time.Parse("2006-01-02", clipRunes(e, 10))
	if err != nil {
		return false // includes the defensive relative-form branch: never past
	}
	return d.Before(truncateToDate(timeNow()))
}

func truncateToDate(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// ---------------------------------------------------------------------------
// Half-life — Python Rec.half_life_days
// ---------------------------------------------------------------------------

var halfLifeRe = regexp.MustCompile(`^\+?(\d+(?:\.\d+)?)\s*([dwmy])?$`)

var halfLifeMult = map[string]float64{"d": 1.0, "w": 7.0, "m": 30.0, "y": 365.0}

var layerHalfLife = map[string]float64{"rule": math.Inf(1), "project": 30.0, "handoff": 3.0}

func halfLifeDays(rec store.Record) float64 {
	if v := rec.Front["half_life"]; v != nil {
		s := strings.ToLower(strings.TrimSpace(scalarString(v)))
		switch s {
		case "inf", "infinity", "none", "never":
			return math.Inf(1)
		}
		if m := halfLifeRe.FindStringSubmatch(s); m != nil {
			num, _ := strconv.ParseFloat(m[1], 64)
			unit := m[2]
			if unit == "" {
				unit = "d"
			}
			return math.Max(0.1, num*halfLifeMult[unit])
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) {
			return math.Max(0.1, f)
		}
	}
	if hl, ok := layerHalfLife[rec.Layer]; ok {
		return hl
	}
	return 14.0
}

// HalfLifeDays exposes a record's half-life in days (Python
// Rec.half_life_days) for the debug surfaces: +Inf for rules and explicit
// "inf", the layer default otherwise.
func HalfLifeDays(rec store.Record) float64 { return halfLifeDays(rec) }

// urgentTagFragments mirrors Python URGENT_TAG_FRAGMENTS: a record whose tags
// mention security work decays slower (urgency multiplier 1.5).
var urgentTagFragments = []string{"security", "guard", "safety"}

// RetentionScore is Python retention_score:
//
//	S = decay · 2^(−days_since_last_used / half_life) · (1+ln(1+uses)) · urgency
//
// days is clamped at 0, so a record last used today is not penalised; an
// unparsable or absent last_used counts as today.
func RetentionScore(rec store.Record) float64 {
	days := 0
	if v, ok := rec.Front["last_used"]; ok {
		if t, err := time.Parse("2006-01-02", strings.TrimSpace(scalarString(v))); err == nil {
			now := timeNow()
			// Civil-date difference in UTC so a DST change cannot shift the day.
			a := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
			b := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
			days = int(a.Sub(b) / (24 * time.Hour))
			if days < 0 {
				days = 0
			}
		}
	}
	hl := halfLifeDays(rec)
	falloff := 1.0
	if !math.IsInf(hl, 1) {
		falloff = math.Pow(2, -float64(days)/hl)
	}
	urgency := 1.0
	tags := strings.ToLower(strings.Join(rec.Tags, " "))
	for _, frag := range urgentTagFragments {
		if strings.Contains(tags, frag) {
			urgency = 1.5
			break
		}
	}
	return rec.Decay * falloff * (1.0 + math.Log(1+float64(rec.Uses))) * urgency
}

// scalarString renders a front-matter scalar the way Python str() would;
// unparsable renders (bools, lists) make downstream float parses fail the
// same way Python's would.
func scalarString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case int:
		return strconv.Itoa(x)
	}
	return ""
}

// ---------------------------------------------------------------------------
// Score — Python score()
// ---------------------------------------------------------------------------

// confValue mirrors Python float(meta.get("confidence", 0.8)) with the
// except-fallback 0.8 for unparsable values. A value outside [0,1], "inf" and
// "nan" included, is no confidence either: files are not validated on read, and
// one such record would outrank everything.
func confValue(fm codec.Frontmatter) float64 {
	f := 0.8
	switch x := fm["confidence"].(type) {
	case float64:
		f = x
	case int:
		f = float64(x)
	case string:
		if v, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			f = v
		}
	}
	if !(f >= 0 && f <= 1) {
		return 0.8
	}
	return f
}

// recText reconstructs the record's full file text (front-matter + body)
// for the substring bonus; every token of the raw file survives the
// round-trip, so containment semantics match Python rec.text.lower().
func recText(rec store.Record) string {
	return codec.DumpFront(rec.Front) + "\n" + rec.Body
}

func countIntersection(a, b map[string]bool) int {
	n := 0
	for t := range a {
		if b[t] {
			n++
		}
	}
	return n
}

// reviewedAtKey marks when a person last confirmed a record. It is curation
// metadata, so scoring never reads it.
const reviewedAtKey = "reviewed_at"

// scoreText is recText without reviewed_at: the substring bonus would
// otherwise raise a confirmed record for any query containing "review".
// rec.Front is shared with the caller, so the key is dropped from a copy.
func scoreText(rec store.Record) string {
	if _, ok := rec.Front[reviewedAtKey]; ok {
		front := maps.Clone(rec.Front)
		delete(front, reviewedAtKey)
		rec.Front = front
	}
	return recText(rec)
}

// ScorePart is one named term of a record's score.
type ScorePart struct {
	Name  string
	Value float64
}

// Score terms, in the order they are added.
const (
	partLayer = iota
	partTitle
	partTags
	partBody
	partSubstring
	partConfidence
	partScope
	partUsedToday
	partExpired
	partInactive
	partRecency
	partUses
	numScoreParts
)

var scorePartNames = [numScoreParts]string{
	"layer", "title", "tags", "body", "substring", "confidence",
	"scope", "used_today", "expired", "inactive", "recency", "uses",
}

// ScoreParts explains Score: every term in a fixed order, zero terms
// included. The values summed in that order, times rec.Decay, equal
// Score(rec, query, scope, w) exactly.
func ScoreParts(rec store.Record, query, scope string, w schema.Scoring) []ScorePart {
	var values [numScoreParts]float64
	scoreTerms(rec, query, scope, w, &values)
	out := make([]ScorePart, numScoreParts)
	for i, v := range values {
		out[i] = ScorePart{Name: scorePartNames[i], Value: v}
	}
	return out
}

// Score rates one record against a query and scope, mirroring Python
// score(): layer base weight, token overlaps (title ×4, tags ×3, body ×1,
// whole-text substring +1.5 per >2-rune query token), confidence term,
// scope match +3, used-today +0.2, expired −5, inactive −10, half-life
// recency term and capped uses term, all multiplied by decay.
func Score(rec store.Record, query, scope string, w schema.Scoring) float64 {
	var values [numScoreParts]float64 // stays on the stack
	return scoreTerms(rec, query, scope, w, &values) * rec.Decay
}

// realised returns the part to record for a step that moved the running sum
// from prev to next. That is term itself, except where the compiler fused the
// weight multiplication into the addition and next is 1 ulp away from
// prev+term; the parts must still add up to the score.
func realised(prev, next, term float64) float64 {
	if prev+term == next {
		return term
	}
	return next - prev
}

// scoreTerms is the single implementation behind Score and ScoreParts: it
// returns the undecayed score and stores each term in parts.
func scoreTerms(rec store.Record, query, scope string, w schema.Scoring, parts *[numScoreParts]float64) float64 {
	s := LayerWeight(rec.Layer)
	parts[partLayer] = s
	qTokens := Tokens(query)
	if len(qTokens) > 0 {
		titleT := Tokens(strField(rec.Front, "title"))
		bodyT := Tokens(rec.Body)
		tagT := Tokens(strings.Join(rec.Tags, " "))
		// Layer weights and these terms are small multiples of 0.5, so adding
		// them one by one is exact.
		parts[partTitle] = 4.0 * float64(countIntersection(qTokens, titleT))
		parts[partTags] = 3.0 * float64(countIntersection(qTokens, tagT))
		parts[partBody] = 1.0 * float64(countIntersection(qTokens, bodyT))
		s += parts[partTitle] + parts[partTags] + parts[partBody]
		low := strings.ToLower(scoreText(rec))
		for q := range qTokens {
			if rlen(q) > 2 && strings.Contains(low, q) {
				s += 1.5
				parts[partSubstring] += 1.5
			}
		}
	}
	// The weighted terms stay written as s + weight*value, which the compiler
	// may fuse, so scores are bit-identical to those before the parts existed.
	conf := confValue(rec.Front)
	next := s + w.WConf*conf
	parts[partConfidence] = realised(s, next, float64(w.WConf*conf))
	s = next
	if scope != "" && rec.Scope == scope {
		parts[partScope] = 3.0
		s += parts[partScope]
	}
	if strField(rec.Front, "last_used") == today() {
		parts[partUsedToday] = 0.2
		s += parts[partUsedToday]
	}
	if Expired(rec) {
		parts[partExpired] = -5.0
		s += parts[partExpired]
	}
	if rec.Status != "active" {
		parts[partInactive] = -10.0
		s += parts[partInactive]
	}
	// Parse the civil date as LOCAL midnight (matching Python's
	// date.fromisoformat, which is timezone-naive): subtracting local
	// midnight from local midnight gives the exact calendar-day delta in
	// every timezone. time.Parse (UTC) here made `dd` wrong for ~7h each
	// day in UTC+7 (local-midnight minus UTC-midnight).
	if lu, err := time.ParseInLocation("2006-01-02", strField(rec.Front, "last_used"), time.Local); err == nil {
		hl := halfLifeDays(rec)
		dd := int(truncateToDate(timeNow()).Sub(lu).Hours() / 24)
		if dd < 0 {
			dd = 0
		}
		recency := 1.0
		if !math.IsInf(hl, 1) {
			recency = math.Pow(0.5, float64(dd)/hl)
		}
		next = s + w.WRecency*recency
		parts[partRecency] = realised(s, next, float64(w.WRecency*recency))
		s = next
	}
	parts[partUses] = math.Min(w.WUses*math.Log2(1+float64(rec.Uses)), 2.5)
	s += parts[partUses]
	return s
}
