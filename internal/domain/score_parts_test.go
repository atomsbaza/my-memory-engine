package domain

import (
	"maps"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/codec"
	"github.com/atomsbaza/my-memory-engine/internal/schema"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

// pinLocalClock fixes "now" at local noon, so calendar-day deltas against the
// local-midnight last_used dates are the same in every timezone.
func pinLocalClock(t *testing.T) {
	t.Helper()
	prev := timeNow
	timeNow = func() time.Time { return time.Date(2026, 1, 15, 12, 0, 0, 0, time.Local) }
	t.Cleanup(func() { timeNow = prev })
}

type scoreCase struct {
	name  string
	rec   store.Record
	query string
	scope string
	w     schema.Scoring
}

func scoreRec(layer, status string, decay float64, uses int, expires, body string, tags []string, front codec.Frontmatter) store.Record {
	front["id"] = layer + ".0000aaaa"
	front["layer"] = layer
	front["scope"] = "project:Demo"
	front["status"] = status
	return store.Record{
		ID: layer + ".0000aaaa", Layer: layer, Scope: "project:Demo", Status: status,
		Decay: decay, Uses: uses, Expires: expires, Body: body, Tags: tags, Front: front,
	}
}

// scoreCases only uses inputs whose library maths is exact on every platform
// (Log2 of powers of two, whole half-lives), so the captured values do not
// depend on the Go math implementation of one architecture.
func scoreCases() []scoreCase {
	exact := schema.Scoring{WConf: 2, WRecency: 0.5, WUses: 1, TauDays: 14, ThresholdHook: 6}
	odd := schema.Scoring{WConf: 0.7, WRecency: 0.3, WUses: 0.1, TauDays: 14, ThresholdHook: 6}
	odd2 := schema.Scoring{WConf: 1.3, WRecency: 1.7, WUses: 0.9, TauDays: 14, ThresholdHook: 6}
	full := func() store.Record {
		return scoreRec("lesson", "active", 1, 0, "none", "cache invalidation needs a review of the mtime key",
			[]string{"cache", "review"}, codec.Frontmatter{"title": "Cache key", "confidence": "0.7", "last_used": "2026-01-15"})
	}
	half := func(layer, lastUsed, conf string, uses int, decay float64) store.Record {
		return scoreRec(layer, "active", decay, uses, "none", "alpha beta gamma", []string{"alpha"},
			codec.Frontmatter{"title": "alpha", "confidence": conf, "last_used": lastUsed})
	}
	return []scoreCase{
		{"full overlap", full(), "cache key review", "project:Demo", DefaultScoring},
		{"review query", full(), "please review this", "", DefaultScoring},
		{"thai", scoreRec("decision", "active", 1, 2, "none", "ใช้ฐานข้อมูลในเครื่องเท่านั้น", nil,
			codec.Frontmatter{"title": "ฐานข้อมูล"}), "ฐานข้อมูล ในเครื่อง", "", DefaultScoring},
		{"expired decayed", scoreRec("handoff", "active", 0.37, 0, "2026-01-01", "handoff notes", nil,
			codec.Frontmatter{"confidence": "0.6"}), "handoff notes", "project:Demo", DefaultScoring},
		{"inactive no query", scoreRec("lesson", "superseded", 1, 5, "none", "old", nil,
			codec.Frontmatter{}), "", "", DefaultScoring},
		{"rule other scope", scoreRec("rule", "active", 1, 0, "none", "always test", nil,
			codec.Frontmatter{}), "", "project:Else", DefaultScoring},
		{"unparsable confidence", scoreRec("ops", "active", 0.5, 0, "2026-02-01", "ops row", nil,
			codec.Frontmatter{"confidence": "high"}), "ops", "", DefaultScoring},
		{"exact recency", half("project", "2025-12-16", "0.5", 3, 1), "alpha", "", exact},
		{"exact uses capped", half("lesson", "2026-01-01", "1.0", 7, 0.25), "beta gamma", "project:Demo", exact},
		{"odd lesson", half("lesson", "2026-01-01", "0.7", 1, 0.37), "alpha beta", "project:Demo", odd},
		{"odd decision", half("decision", "2026-01-15", "0.8", 3, 1), "gamma", "", odd},
		{"odd knowledge", half("knowledge", "2026-01-01", "0.9", 0, 1), "", "", odd},
		{"odd rule", half("rule", "2026-01-01", "0.7", 7, 0.9), "", "", odd},
		{"odd handoff", half("handoff", "2026-01-12", "0.3", 1, 1), "", "", odd},
		{"odd project", half("project", "2025-12-16", "0.1", 3, 1), "", "", odd},
		{"odd2 ops", half("ops", "2026-01-01", "0.7", 0, 1), "", "", odd2},
		{"odd2 knowledge", half("knowledge", "2026-01-01", "0.3", 1, 1), "", "", odd2},
		{"odd2 lesson", half("lesson", "2026-01-01", "0.9", 0, 1), "alpha", "", odd2},
		{"odd2 decision", half("decision", "2026-01-15", "0.1", 0, 1), "", "", odd2},
	}
}

// Captured from Score as it was before it was rebuilt on named parts (hex
// floats: the comparison is bit for bit). The old code let the compiler fuse
// weight*value+sum, so one row differs by 1 ulp between fusing (arm64) and
// non-fusing (amd64) builds; unfusedScores holds the second value.
var capturedScores = map[string]float64{
	"full overlap":          0x1.c666666666666p+04,
	"review query":          0x1.2ccccccccccccp+03,
	"thai":                  0x1.a99999999999ap+03,
	"expired decayed":       0x1.09374bc6a7efap+01,
	"inactive no query":     -0x1.8cccccccccccdp+02,
	"rule other scope":      0x1.b333333333333p+02,
	"unparsable confidence": 0x1.e666666666666p+00,
	"exact recency":         0x1.0cp+04,
	"exact uses capped":     0x1.f8p+01,
	"odd lesson":            0x1.bbc36113404ebp+02,
	"odd decision":          0x1.90a3d70a3d70ap+02,
	"odd knowledge":         0x1.c7ae147ae147ap+00,
	"odd rule":              0x1.98624dd2f1aap+02,
	"odd handoff":           0x1.3ae147ae147aep+01,
	"odd project":           0x1.1ae147ae147afp+02,
	"odd2 ops":              0x1.2147ae147ae14p+01,
	"odd2 knowledge":        0x1.91eb851eb851ep+01,
	"odd2 lesson":           0x1.d0a3d70a3d70ap+03,
	"odd2 decision":         0x1.21eb851eb851fp+02,
}

var unfusedScores = map[string]float64{
	"odd2 knowledge": 0x1.91eb851eb851fp+01,
}

func TestScoreParityWithCapturedValues(t *testing.T) {
	pinLocalClock(t)
	cases := scoreCases()
	if len(cases) != len(capturedScores) {
		t.Fatalf("%d cases for %d captured scores", len(cases), len(capturedScores))
	}
	for _, c := range cases {
		want, ok := capturedScores[c.name]
		if !ok {
			t.Fatalf("%s: no captured score", c.name)
		}
		got := Score(c.rec, c.query, c.scope, c.w)
		if alt, has := unfusedScores[c.name]; has && got == alt {
			continue
		}
		if got != want {
			t.Errorf("%s: Score = %x, want %x", c.name, got, want)
		}
	}
}

func TestScoreIgnoresReviewedAt(t *testing.T) {
	pinLocalClock(t)
	plain := scoreRec("lesson", "active", 1, 0, "none", "cache key", nil, codec.Frontmatter{"title": "cache"})
	reviewed := scoreRec("lesson", "active", 1, 0, "none", "cache key", nil,
		codec.Frontmatter{"title": "cache", "reviewed_at": "2026-01-10"})
	for _, q := range []string{"please review this", "reviewed cache", "note from 2026-01-10"} {
		want := Score(plain, q, "", DefaultScoring)
		if got := Score(reviewed, q, "", DefaultScoring); got != want {
			t.Errorf("query %q: reviewed_at changed the score: %v, want %v", q, got, want)
		}
	}
	if got := reviewed.Front["reviewed_at"]; got != "2026-01-10" {
		t.Errorf("Score mutated Front: reviewed_at = %v", got)
	}
}

func sumParts(parts []ScorePart, decay float64) float64 {
	sum := 0.0
	for _, p := range parts {
		sum += p.Value
	}
	return sum * decay
}

var wantPartNames = []string{
	"layer", "title", "tags", "body", "substring", "confidence",
	"scope", "used_today", "expired", "inactive", "recency", "uses",
}

func TestScorePartsValues(t *testing.T) {
	pinLocalClock(t)
	rec := scoreRec("lesson", "superseded", 0.5, 3, "2026-01-01", "beta delta", []string{"gamma"},
		codec.Frontmatter{"title": "alpha", "confidence": "0.5", "last_used": "2026-01-15"})
	w := schema.Scoring{WConf: 2, WRecency: 0.5, WUses: 1}
	parts := ScoreParts(rec, "alpha beta gamma", "project:Demo", w)
	want := []float64{3, 4, 3, 1, 3, 1, 3, 0.2, -5, -10, 0.5, 2}
	if len(parts) != len(wantPartNames) {
		t.Fatalf("got %d parts, want %d", len(parts), len(wantPartNames))
	}
	for i, p := range parts {
		if p.Name != wantPartNames[i] || !floatEq(p.Value, want[i]) {
			t.Errorf("part %d = %s %v, want %s %v", i, p.Name, p.Value, wantPartNames[i], want[i])
		}
	}
}

// The sweep uses weights whose products are not exact, where a fused
// multiply-add can leave the running sum 1 ulp away from sum+product.
func TestScorePartsSumToScore(t *testing.T) {
	pinLocalClock(t)
	weights := []float64{0, 0.1, 0.3, 0.7, 0.9, 1, 1.3, 1.7, 2.9, 3.14159}
	for _, c := range scoreCases() {
		if got, want := sumParts(ScoreParts(c.rec, c.query, c.scope, c.w), c.rec.Decay), Score(c.rec, c.query, c.scope, c.w); got != want {
			t.Fatalf("%s: parts sum %x, Score %x", c.name, got, want)
		}
		front := maps.Clone(c.rec.Front)
		rec := c.rec
		rec.Front = front
		for _, wc := range weights {
			for _, wr := range weights {
				for conf := 0; conf <= 100; conf += 3 {
					front["confidence"] = float64(conf) / 100
					w := schema.Scoring{WConf: wc, WRecency: wr, WUses: wc / 3}
					got := sumParts(ScoreParts(rec, c.query, c.scope, w), rec.Decay)
					if want := Score(rec, c.query, c.scope, w); got != want {
						t.Fatalf("%s wc=%v wr=%v conf=%d: parts sum %x, Score %x", c.name, wc, wr, conf, got, want)
					}
				}
			}
		}
	}
}

// A hand-written or synced record can hold any text; a score that is not a
// number would put it first in every recall.
func TestScoreIsAlwaysFinite(t *testing.T) {
	pinLocalClock(t)
	for _, key := range []string{"confidence", "half_life", "decay"} {
		for _, v := range []string{"inf", "-inf", "nan", "1e999", "7", "-3"} {
			path := filepath.Join(t.TempDir(), "r.md")
			text := "---\nid: lesson.0000000a\ntitle: cache\nlayer: lesson\nscope: global\nstatus: active\nlast_used: 2026-01-05\n" + key + ": " + v + "\n---\ncache key\n"
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			rec, err := store.ReadRecord(path)
			if err != nil {
				t.Fatal(err)
			}
			if s := Score(rec, "cache key", "", DefaultScoring); math.IsNaN(s) || math.IsInf(s, 0) || s > 50 {
				t.Errorf("%s: %s gives score %v", key, v, s)
			}
		}
	}
}
