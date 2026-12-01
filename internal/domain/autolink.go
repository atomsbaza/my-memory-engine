package domain

import (
	"fmt"
	"sort"

	"github.com/atomsbaza/my-memory-engine/internal/store"
)

const (
	// AutoLinkMin and AutoLinkMax define the Zettelkasten Jaccard band:
	// related enough to connect, distinct enough not to be a duplicate (>=0.88).
	AutoLinkMin          = 0.40
	AutoLinkMax          = 0.87
	AutoLinkMaxPerRecord = 3
)

// AutoLinkOptions controls batch Zettelkasten auto-linking.
type AutoLinkOptions struct {
	MinSim   float64 // default AutoLinkMin (0.40)
	MaxSim   float64 // default AutoLinkMax (0.87)
	MaxLinks int     // default AutoLinkMaxPerRecord (3)
	DryRun   bool
}

// AutoLinkCandidate records the new related IDs planned/applied for one record.
type AutoLinkCandidate struct {
	ID    string
	Added []string
}

// AutoLinkResult reports the outcome of an AutoLink pass.
type AutoLinkResult struct {
	DryRun     bool
	Candidates []AutoLinkCandidate
	Updated    int
	LinksAdded int
}

// findRelatedIDs returns up to maxNew record IDs from corpus whose token
// Jaccard similarity with selfToks falls within [minSim, maxSim], sorted by
// similarity desc then ID asc.
func findRelatedIDs(
	self store.Record,
	selfToks map[string]bool,
	corpus []store.Record,
	corpusToks []map[string]bool,
	minSim, maxSim float64,
	maxNew int,
	skip map[string]bool,
) []string {
	if maxNew <= 0 || len(selfToks) == 0 || len(corpus) == 0 {
		return nil
	}
	type hit struct {
		id  string
		sim float64
	}
	var hits []hit
	for i, r := range corpus {
		if r.ID == "" || r.ID == self.ID || r.Status != "active" || r.Sensitivity == "quarantine" {
			continue
		}
		if skip[r.ID] {
			continue
		}
		if self.Scope != "" && r.Scope != "" && r.Scope != self.Scope && r.Scope != "global" && self.Scope != "global" {
			continue
		}
		sim := Jaccard(selfToks, corpusToks[i])
		if sim >= minSim && sim <= maxSim {
			hits = append(hits, hit{id: r.ID, sim: sim})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].sim != hits[j].sim {
			return hits[i].sim > hits[j].sim
		}
		return hits[i].id < hits[j].id
	})
	if len(hits) > maxNew {
		hits = hits[:maxNew]
	}
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.id
	}
	return out
}

// AutoLink scans active non-quarantine records under lock, computes Zettelkasten
// related edges within [MinSim, MaxSim], and persists up to MaxLinks per record.
func AutoLink(root string, o AutoLinkOptions) (AutoLinkResult, error) {
	if o.MinSim <= 0 {
		o.MinSim = AutoLinkMin
	}
	if o.MaxSim <= 0 {
		o.MaxSim = AutoLinkMax
	}
	if o.MaxLinks <= 0 {
		o.MaxLinks = AutoLinkMaxPerRecord
	}
	res := AutoLinkResult{DryRun: o.DryRun}
	err := store.WithLock(root, func() error {
		recs, err := store.Scan(root)
		if err != nil {
			return fmt.Errorf("domain: autolink: %w", err)
		}
		active := make([]store.Record, 0, len(recs))
		for _, r := range recs {
			if r.Status == "active" && r.Sensitivity != "quarantine" && r.ID != "" {
				active = append(active, r)
			}
		}
		toks := make([]map[string]bool, len(active))
		for i, r := range active {
			toks[i] = Tokens(CoreText(r.Title, r.Body))
		}

		type update struct {
			rec    store.Record
			merged []string
			added  []string
		}
		var updates []update
		for i, r := range active {
			existing := evidenceStringsKey(r.Front, "related")
			if len(existing) >= o.MaxLinks {
				continue
			}
			skip := make(map[string]bool, len(existing)+4)
			for _, id := range existing {
				skip[id] = true
			}
			for _, key := range []string{"supersedes", "superseded_by"} {
				if id := strField(r.Front, key); id != "" {
					skip[id] = true
				}
			}
			if cs, ok := r.Front["contradicts"].([]string); ok {
				for _, id := range cs {
					skip[id] = true
				}
			}
			added := findRelatedIDs(r, toks[i], active, toks, o.MinSim, o.MaxSim, o.MaxLinks-len(existing), skip)
			if len(added) == 0 {
				continue
			}
			merged := make([]string, 0, len(existing)+len(added))
			merged = append(merged, existing...)
			merged = append(merged, added...)
			res.Candidates = append(res.Candidates, AutoLinkCandidate{ID: r.ID, Added: added})
			updates = append(updates, update{rec: r, merged: merged, added: added})
		}

		if o.DryRun || len(updates) == 0 {
			return nil
		}
		for _, u := range updates {
			m := cloneFront(u.rec.Front)
			m["related"] = u.merged
			if werr := rewriteRecord(u.rec.Path, u.rec.Body, m); werr != nil {
				return fmt.Errorf("domain: autolink %s: %w", u.rec.ID, werr)
			}
			res.Updated++
			res.LinksAdded += len(u.added)
		}
		if rerr := ReindexRoot(root); rerr != nil {
			return fmt.Errorf("domain: autolink updated %d records but reindex failed: %w", res.Updated, rerr)
		}
		return nil
	})
	return res, err
}
