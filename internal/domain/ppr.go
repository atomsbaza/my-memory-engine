package domain

import (
	"regexp"
	"sort"

	"github.com/atomsbaza/my-memory-engine/internal/store"
)

const (
	pprAlpha = 0.85
	pprIters = 15
)

var idRefRe = regexp.MustCompile(`\[id:\s*([a-z]+\.[0-9a-f]{8,16})\]`)

// pprIDs runs Personalized PageRank over the undirected memory graph built
// from preEdges (when non-nil) or extracted from recs, seeded by seeds
// (top-ranked query hits). Returns nil immediately when seeds are empty or the
// graph has no edges.
func pprIDs(recs []store.Record, seeds []string, limit int, preEdges [][2]string) []string {
	if len(seeds) == 0 || len(recs) == 0 {
		return nil
	}
	present := make(map[string]bool, len(recs))
	for _, r := range recs {
		if r.ID != "" {
			present[r.ID] = true
		}
	}

	adj := make(map[string][]string, len(recs))
	edgeSeen := make(map[[2]string]bool)
	addEdge := func(a, b string) {
		if a == "" || b == "" || a == b || !present[a] || !present[b] {
			return
		}
		if a > b {
			a, b = b, a
		}
		k := [2]string{a, b}
		if edgeSeen[k] {
			return
		}
		edgeSeen[k] = true
		adj[a] = append(adj[a], b)
		adj[b] = append(adj[b], a)
	}

	if preEdges != nil {
		for _, e := range preEdges {
			addEdge(e[0], e[1])
		}
	} else {
		for _, r := range recs {
			if r.ID == "" {
				continue
			}
			for _, key := range []string{"supersedes", "superseded_by", "promoted_from", "compacted_into"} {
				if target := strField(r.Front, key); target != "" {
					addEdge(r.ID, target)
				}
			}
			for _, key := range []string{"evidence", "related"} {
				if list, ok := r.Front[key].([]string); ok {
					for _, target := range list {
						addEdge(r.ID, target)
					}
				}
			}
			for _, m := range idRefRe.FindAllStringSubmatch(r.Body, -1) {
				addEdge(r.ID, m[1])
			}
		}
	}

	if len(edgeSeen) == 0 {
		return nil
	}

	// Build personalization vector over top 10 unique seeds present in recs.
	p := make(map[string]float64, 10)
	var sumP float64
	addedSeeds := 0
	for _, s := range seeds {
		if !present[s] {
			continue
		}
		if _, dup := p[s]; dup {
			continue
		}
		w := 1.0 / float64(addedSeeds+1)
		p[s] = w
		sumP += w
		addedSeeds++
		if addedSeeds >= 10 {
			break
		}
	}
	if sumP == 0 {
		return nil
	}
	for id := range p {
		p[id] /= sumP
	}

	// Power iteration: r = (1-alpha)*p + alpha*(M*r + dangling*p).
	rank := make(map[string]float64, len(present))
	for id, w := range p {
		rank[id] = w
	}
	for iter := 0; iter < pprIters; iter++ {
		next := make(map[string]float64, len(present))
		var dangling float64
		for id, val := range rank {
			if val == 0 {
				continue
			}
			nbrs := adj[id]
			if len(nbrs) == 0 {
				dangling += val
				continue
			}
			share := pprAlpha * val / float64(len(nbrs))
			for _, nb := range nbrs {
				next[nb] += share
			}
		}
		teleport := (1.0 - pprAlpha) + pprAlpha*dangling
		for id, w := range p {
			next[id] += teleport * w
		}
		rank = next
	}

	var out []string
	for id, score := range rank {
		if len(adj[id]) > 0 && score > 0 {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if rank[out[i]] != rank[out[j]] {
			return rank[out[i]] > rank[out[j]]
		}
		return out[i] < out[j]
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}
