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

func TestPPRCachedEdgesMatchInMemory(t *testing.T) {
	recs := []store.Record{
		{
			ID: "lesson.aaaaaaaa", Layer: "lesson", Scope: "global", Status: "active",
			Created: "2026-11-20", Decay: 1.0, Uses: 3,
			Front: codec.Frontmatter{"title": "OAuth PKCE", "confidence": 0.95, "evidence": []string{"decision.bbbbbbbb"}},
			Body:  "Always use oauth pkce challenge.",
		},
		{
			ID: "decision.bbbbbbbb", Layer: "decision", Scope: "global", Status: "active",
			Created: "2026-11-20", Decay: 1.0,
			Front: codec.Frontmatter{"title": "Token Rotation", "confidence": 0.9},
			Body:  "Rotate refresh tokens; see [id: lesson.cccccccc].",
		},
		{
			ID: "lesson.cccccccc", Layer: "lesson", Scope: "global", Status: "active",
			Created: "2026-11-20", Decay: 1.0,
			Front: codec.Frontmatter{"title": "Keychain Storage", "confidence": 0.9},
			Body:  "Hardware enclave.",
		},
	}
	seeds := []string{"lesson.aaaaaaaa"}
	inMem := pprIDs(recs, seeds, 10, nil)
	cached := pprIDs(recs, seeds, 10, [][2]string{
		{"lesson.aaaaaaaa", "decision.bbbbbbbb"},
		{"decision.bbbbbbbb", "lesson.cccccccc"},
	})
	if len(inMem) == 0 || len(inMem) != len(cached) {
		t.Fatalf("length mismatch: inMem=%v cached=%v", inMem, cached)
	}
	for i := range inMem {
		if inMem[i] != cached[i] {
			t.Fatalf("rank %d mismatch: inMem=%v cached=%v", i, inMem, cached)
		}
	}
}

func TestPickForQueryPropagatesLoadEdgesError(t *testing.T) {
	recs := []store.Record{
		{ID: "lesson.aaaaaaaa", Layer: "lesson", Scope: "global", Status: "active", Created: "2026-11-20", Decay: 1.0, Body: "oauth pkce"},
	}
	_, err := PickForQuery(recs, RetrievalOptions{
		Query: "oauth pkce",
		Scope: "global",
		LoadEdges: func() ([][2]string, error) {
			return nil, errf(1, "synthetic load edges failure")
		},
	})
	if err == nil {
		t.Fatal("PickForQuery must propagate LoadEdges error, got nil")
	}
}
