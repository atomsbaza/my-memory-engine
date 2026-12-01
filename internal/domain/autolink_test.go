package domain

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/atomsbaza/my-memory-engine/internal/store"
)

func initAutoLinkTestHome(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{".memory", "lessons", "decisions", "knowledge", "projects", "rules"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestAutoLinkJaccardBandAndCap(t *testing.T) {
	root := initAutoLinkTestHome(t)

	// Base record: 5 distinct tokens ("alpha bravo charlie delta echo").
	base, err := Add(root, store.Record{
		Layer: "lesson", Scope: "global",
		Body: "alpha bravo charlie delta echo",
	}, AddOptions{NoCommit: true, Created: "2026-12-01"})
	if err != nil {
		t.Fatalf("add base: %v", err)
	}

	// Related candidates in [0.40, 0.87] Jaccard band with base (4 candidates -> cap 3).
	relBodies := []string{
		"alpha bravo charlie foxtrot",         // 3/6 = 0.50
		"alpha bravo charlie golf",            // 3/6 = 0.50
		"alpha bravo charlie hotel",           // 3/6 = 0.50
		"alpha bravo india juliet kilo",       // 2/8 = 0.25 -> out (< 0.40) unless compared with others
	}
	for i, b := range relBodies {
		if _, err := Add(root, store.Record{
			Layer: "lesson", Scope: "global", Body: b,
		}, AddOptions{NoCommit: true, Created: "2026-12-01"}); err != nil {
			t.Fatalf("add rel %d: %v", i, err)
		}
	}
	// Unrelated record (< 0.40 with everything).
	unrel, err := Add(root, store.Record{
		Layer: "lesson", Scope: "global",
		Body: "zulu yankee xray whiskey victor",
	}, AddOptions{NoCommit: true, Created: "2026-12-01"})
	if err != nil {
		t.Fatalf("add unrelated: %v", err)
	}

	// DryRun must report candidates without mutating disk.
	dryRes, err := AutoLink(root, AutoLinkOptions{DryRun: true})
	if err != nil {
		t.Fatalf("AutoLink dry-run: %v", err)
	}
	if len(dryRes.Candidates) == 0 || dryRes.Updated != 0 {
		t.Fatalf("expected candidates>0 and updated=0 on dry-run, got %+v", dryRes)
	}

	// Apply must persist up to MaxLinks=3 per record, never linking unrelated.
	res, err := AutoLink(root, AutoLinkOptions{})
	if err != nil {
		t.Fatalf("AutoLink apply: %v", err)
	}
	if res.Updated == 0 || res.LinksAdded == 0 {
		t.Fatalf("expected updates on apply, got %+v", res)
	}

	// Second run must be idempotent.
	res2, err := AutoLink(root, AutoLinkOptions{})
	if err != nil {
		t.Fatalf("AutoLink second run: %v", err)
	}
	if res2.Updated != 0 || len(res2.Candidates) != 0 {
		t.Fatalf("expected idempotent second run, got %+v", res2)
	}

	recs, err := store.Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		rel, _ := r.Front["related"].([]string)
		if len(rel) > AutoLinkMaxPerRecord {
			t.Fatalf("record %s exceeded cap %d: %v", r.ID, AutoLinkMaxPerRecord, rel)
		}
		if r.ID == unrel.ID && len(rel) != 0 {
			t.Fatalf("unrelated record %s should have 0 links, got %v", r.ID, rel)
		}
		if r.ID == base.ID && len(rel) != AutoLinkMaxPerRecord {
			t.Fatalf("base record %s expected %d links, got %v", r.ID, AutoLinkMaxPerRecord, rel)
		}
	}

	// Add with AutoLink: true links at creation time.
	added, err := Add(root, store.Record{
		Layer: "lesson", Scope: "global",
		Body: "alpha bravo charlie lima",
	}, AddOptions{NoCommit: true, AutoLink: true, Created: "2026-12-01"})
	if err != nil {
		t.Fatalf("add with AutoLink: %v", err)
	}
	if len(added.Related) == 0 {
		t.Fatalf("expected Add(..., AutoLink: true) to populate Related")
	}
}

func TestAutoLinkEnablesPPRMultiHop(t *testing.T) {
	root := initAutoLinkTestHome(t)

	// A ("oauth pkce mobile token") <-> B ("oauth pkce mobile session rotation") <-> C ("session rotation enclave key")
	// Query "oauth pkce" matches A directly; A shares 0 tokens with C, so C only
	// surfaces if AutoLink builds related edges and PPR walks A -> B -> C.
	rA, err := Add(root, store.Record{
		Layer: "lesson", Scope: "global",
		Body: "oauth pkce mobile token",
	}, AddOptions{NoCommit: true, Confidence: "0.95", Created: "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Add(root, store.Record{
		Layer: "lesson", Scope: "global",
		Body: "oauth pkce mobile session rotation",
	}, AddOptions{NoCommit: true, Confidence: "0.95", Created: "2026-12-01"}); err != nil {
		t.Fatal(err)
	}
	rC, err := Add(root, store.Record{
		Layer: "lesson", Scope: "global",
		Body: "mobile session rotation hardware enclave",
	}, AddOptions{NoCommit: true, Confidence: "0.95", Created: "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := AutoLink(root, AutoLinkOptions{}); err != nil {
		t.Fatalf("AutoLink: %v", err)
	}
	recs, err := store.Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	// Bump Uses on rA so it clears the selection threshold directly.
	for i := range recs {
		if recs[i].ID == rA.ID {
			recs[i].Uses = 4
		}
	}
	hits, err := SelectFrom(recs, SelectOptions{Query: "oauth pkce", Limit: 5})
	if err != nil {
		t.Fatalf("SelectFrom: %v", err)
	}
	foundC := false
	for _, h := range hits {
		if h.ID == rC.ID {
			foundC = true
			break
		}
	}
	if !foundC {
		t.Fatalf("expected AutoLink + PPR to surface 2-hop record %s, got %+v", rC.ID, hits)
	}
}
