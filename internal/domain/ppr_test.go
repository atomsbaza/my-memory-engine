package domain

import (
	"testing"

	"github.com/atomsbaza/my-memory-engine/internal/codec"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

func TestPPRMultiHopSurfacesLinkedRecord(t *testing.T) {
	// Query matches A ("oauth pkce"); A -> B (evidence), B -> C (body ref).
	// B and C share zero query tokens, yet PPR surfaces them when A matches.
	recs := []store.Record{
		{
			ID: "lesson.aaaaaaaa", Layer: "lesson", Scope: "global", Status: "active",
			Created: "2026-11-20", Decay: 1.0, Uses: 3,
			Front: codec.Frontmatter{
				"title":      "OAuth PKCE",
				"confidence": 0.95,
				"evidence":   []string{"decision.bbbbbbbb"},
			},
			Body: "Always use oauth pkce challenge for mobile login.",
		},
		{
			ID: "decision.bbbbbbbb", Layer: "decision", Scope: "global", Status: "active",
			Created: "2026-11-20", Decay: 1.0,
			Front: codec.Frontmatter{
				"title":      "Token Rotation",
				"confidence": 0.9,
			},
			Body: "Rotate refresh tokens on every use; see [id: lesson.cccccccc].",
		},
		{
			ID: "lesson.cccccccc", Layer: "lesson", Scope: "global", Status: "active",
			Created: "2026-11-20", Decay: 1.0,
			Front: codec.Frontmatter{
				"title":      "Keychain Storage",
				"confidence": 0.9,
			},
			Body: "Persist credentials inside hardware enclave.",
		},
	}

	bd := &Breakdown{}
	hits, err := SelectFrom(recs, SelectOptions{
		Query:     "oauth pkce",
		Limit:     5,
		Breakdown: bd,
	})
	if err != nil {
		t.Fatalf("SelectFrom: %v", err)
	}
	seen := map[string]bool{}
	for _, h := range hits {
		seen[h.ID] = true
	}
	if !seen["lesson.aaaaaaaa"] || !seen["decision.bbbbbbbb"] || !seen["lesson.cccccccc"] {
		t.Fatalf("expected 2-hop PPR to surface A, B, and C; got %+v", seen)
	}
	if bd.Ranks["decision.bbbbbbbb"].Graph == 0 || bd.Ranks["lesson.cccccccc"].Graph == 0 {
		t.Fatalf("expected Graph rank in Breakdown, got %+v", bd.Ranks)
	}

	// Abstention safety: query with zero direct hits must NOT trigger PPR admission.
	noHits, err := SelectFrom(recs, SelectOptions{
		Query: "quantum entanglement banana",
		Limit: 5,
	})
	if err != nil {
		t.Fatalf("SelectFrom abstention: %v", err)
	}
	if len(noHits) != 0 {
		t.Fatalf("expected 0 hits for abstention query, got %d", len(noHits))
	}
}
