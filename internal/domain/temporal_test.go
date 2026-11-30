package domain

import (
	"testing"

	"github.com/atomsbaza/my-memory-engine/internal/codec"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

func TestValidAsOfAndFilterAsOf(t *testing.T) {
	if err := ValidateAsOf(""); err != nil {
		t.Fatalf("empty asOf should be valid: %v", err)
	}
	if err := ValidateAsOf("2026-11-15"); err != nil {
		t.Fatalf("valid date rejected: %v", err)
	}
	for _, bad := range []string{"2026-13-01", "2026/11/15", "2026-11"} {
		if err := ValidateAsOf(bad); err == nil {
			t.Fatalf("expected error for invalid date %q", bad)
		}
	}

	recs := []store.Record{
		{
			ID: "decision.11111111", Layer: "decision", Scope: "global", Status: "superseded",
			Created: "2026-10-01", Body: "Use PostgreSQL 15",
			Front: codec.Frontmatter{
				"title":         "DB v1",
				"valid_from":    "2026-10-01",
				"valid_to":      "2026-11-01",
				"superseded_by": "decision.22222222",
			},
		},
		{
			ID: "decision.22222222", Layer: "decision", Scope: "global", Status: "active",
			Created: "2026-11-01", Body: "Use PostgreSQL 17",
			Front: codec.Frontmatter{
				"title":      "DB v2",
				"valid_from": "2026-11-01",
				"supersedes": "decision.11111111",
			},
		},
		{
			ID: "lesson.33333333", Layer: "lesson", Scope: "global", Status: "active",
			Created: "2026-12-01", Body: "Future lesson",
			Front: codec.Frontmatter{"title": "Future"},
		},
	}

	gotOct := FilterAsOf(recs, "2026-10-15", false)
	if len(gotOct) != 1 || gotOct[0].ID != "decision.11111111" {
		t.Fatalf("2026-10-15 expected only decision.11111111, got %+v", gotOct)
	}

	// Half-open boundary [valid_from, valid_to): on 2026-11-01, v1 is excluded and v2 is active.
	gotNov := FilterAsOf(recs, "2026-11-01", false)
	if len(gotNov) != 1 || gotNov[0].ID != "decision.22222222" {
		t.Fatalf("2026-11-01 expected only decision.22222222, got %+v", gotNov)
	}

	// Future record excluded before its created date.
	gotDec := FilterAsOf(recs, "2026-12-01", false)
	if len(gotDec) != 2 {
		t.Fatalf("2026-12-01 expected 2 records, got %d", len(gotDec))
	}

	// SelectFrom with invalid AsOf returns error.
	if _, err := SelectFrom(recs, SelectOptions{AsOf: "bad-date"}); err == nil {
		t.Fatalf("expected error from SelectFrom on invalid AsOf")
	}

	// Superseded record WITHOUT valid_to uses superseded_by target's valid_from,
	// even inside RenderContext (must not be dropped by double-filtering).
	// Also unnormalized relative Expires ("+21d") must not be treated as expired.
	fallbackRecs := []store.Record{
		{
			ID: "decision.aaaa1111", Layer: "decision", Scope: "global", Status: "superseded",
			Created: "2026-10-01", Decay: 1.0, Uses: 3, Expires: "+21d",
			Body: "Use legacy cache",
			Front: codec.Frontmatter{
				"title":         "Legacy Cache",
				"confidence":    0.95,
				"superseded_by": "decision.bbbb2222",
			},
		},
		{
			ID: "decision.bbbb2222", Layer: "decision", Scope: "global", Status: "active",
			Created: "2026-11-01", Decay: 1.0, Uses: 3,
			Body: "Use modern cache",
			Front: codec.Frontmatter{
				"title":      "Modern Cache",
				"confidence": 0.95,
				"valid_from": "2026-11-01",
				"supersedes": "decision.aaaa1111",
			},
		},
	}
	_, touched, err := RenderContext(fallbackRecs, ContextOptions{Scope: "global", Query: "legacy cache", AsOf: "2026-10-15"})
	if err != nil {
		t.Fatalf("RenderContext fallback: %v", err)
	}
	if len(touched) != 1 || touched[0].ID != "decision.aaaa1111" {
		t.Fatalf("RenderContext superseded_by fallback expected decision.aaaa1111, got %+v", touched)
	}
}
