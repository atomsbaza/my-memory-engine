package domain

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/atomsbaza/my-memory-engine/internal/store"
)

// MaxLinksDepth caps --depth: the supersede chain is walked transitively, so
// an accidental cycle must not ask for unbounded work.
const MaxLinksDepth = 10

var (
	linksIDRe      = regexp.MustCompile(`^[a-z]+\.[0-9a-f]{8,16}$`)
	linksBodyRe    = regexp.MustCompile(`\[id: ([a-z]+\.[0-9a-f]{8,16})\]`)
	linksMentionRe = regexp.MustCompile(`\b(rule|lesson|decision|handoff|knowledge|project)\.[0-9a-f]{8,16}\b`)

	// ErrLinksNotFound indicates the target record ID or unique prefix was not found.
	ErrLinksNotFound = errors.New("record not found")
)

// LinksAmbiguousError is returned when a >=6-char prefix matches multiple records.
type LinksAmbiguousError struct {
	Query      string
	Candidates []store.Record
}

func (e *LinksAmbiguousError) Error() string {
	return fmt.Sprintf("prefix %q ตรงกับ %d records — ระบุให้ยาวขึ้น", e.Query, len(e.Candidates))
}

// LinkRef is one direct or transitive edge from a record to another ID.
type LinkRef struct {
	Kind  string // supersedes | superseded-by | evidence | body-ref | promoted-from | compacted-into | contradicts | related | mention
	ID    string
	Line  int // body-ref / mention only: 1-based line of the first occurrence
	More  int // body-ref / mention only: collapsed duplicate occurrences
	Depth int // supersede-chain expansion (1 = direct edge)
}

// LinkRow is the JSON shape of one edge in LinksPayload.
type LinkRow struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Exists    bool   `json:"exists"`
	File      string `json:"file,omitempty"`
	Title     string `json:"title,omitempty"`
	Line      int    `json:"line,omitempty"`
	More      int    `json:"more,omitempty"`
	Depth     int    `json:"depth,omitempty"`
	OtherRefs int    `json:"other_refs,omitempty"`
	Layer     string `json:"-"`
	Scope     string `json:"-"`
}

// LinksSharedTags is one tag-overlap neighbour entry.
type LinksSharedTags struct {
	ID      string  `json:"id"`
	Overlap float64 `json:"overlap"`
}

// LinksRelated holds same-scope and shared-tags neighbours for a record.
type LinksRelated struct {
	SameScope  []string          `json:"same_scope"`
	SharedTags []LinksSharedTags `json:"shared_tags"`
}

// LinksRecordMeta holds metadata for the target record in LinksPayload.
type LinksRecordMeta struct {
	ID        string  `json:"id"`
	Layer     string  `json:"layer"`
	Scope     string  `json:"scope"`
	Status    string  `json:"status"`
	Title     string  `json:"title"`
	File      string  `json:"file"`
	ValidFrom string  `json:"valid_from,omitempty"`
	ValidTo   string  `json:"valid_to,omitempty"`
	Decay     float64 `json:"-"`
	LastUsed  string  `json:"-"`
}

// LinksPayload is the structured result of BuildLinks.
type LinksPayload struct {
	Record   LinksRecordMeta `json:"record"`
	Outbound []LinkRow       `json:"outbound"`
	Inbound  []LinkRow       `json:"inbound"`
	Related  *LinksRelated   `json:"related,omitempty"`
}

// LinksOptions configures BuildLinks.
type LinksOptions struct {
	Depth    int
	Related  bool
	Mentions bool
}

type linksNode struct {
	rec store.Record
	out []LinkRef
	in  []LinkRef
}

type linksGraph struct {
	byID  map[string]*linksNode
	order []string
}

// BuildLinks resolves query (exact ID or unique >=6-char prefix) and builds
// outbound/inbound edges plus optional related records.
func BuildLinks(recs []store.Record, query string, opts LinksOptions) (LinksPayload, error) {
	depth := opts.Depth
	if depth == 0 {
		depth = 1
	}
	if depth < 1 || depth > MaxLinksDepth {
		return LinksPayload{}, &Error{Code: 2, Msg: fmt.Sprintf("--depth ต้องอยู่ระหว่าง 1 ถึง %d", MaxLinksDepth)}
	}
	target, err := resolveLinksTarget(recs, query)
	if err != nil {
		return LinksPayload{}, err
	}

	g := buildLinksGraph(recs, opts.Mentions)
	node := g.byID[target.ID]
	var outbound, inbound []LinkRef
	if node != nil {
		outbound = append(outbound, node.out...)
		outbound = appendSupersedeChain(outbound, g, node, "out", depth)
		inbound = append(inbound, node.in...)
		inbound = appendSupersedeChain(inbound, g, node, "in", depth)
	}

	var rel *LinksRelated
	if opts.Related {
		rel = RelatedRecords(recs, target)
	}

	payload := LinksPayload{
		Outbound: linksRows(g, outbound),
		Inbound:  linksRows(g, inbound),
		Related:  rel,
	}
	payload.Record = LinksRecordMeta{
		ID:        target.ID,
		Layer:     target.Layer,
		Scope:     target.Scope,
		Status:    target.Status,
		Title:     target.Title,
		File:      target.Rel,
		ValidFrom: strField(target.Front, "valid_from"),
		ValidTo:   strField(target.Front, "valid_to"),
		Decay:     target.Decay,
		LastUsed:  lastUsedStr(target),
	}
	return payload, nil
}

// FormatLinksText renders LinksPayload in the human-readable CLI/MCP format.
func FormatLinksText(p LinksPayload, recs []store.Record) string {
	byID := make(map[string]store.Record, len(recs))
	for _, r := range recs {
		byID[r.ID] = r
	}
	var b strings.Builder
	fmt.Fprintf(&b, "record  %s  [%s/%s]  status=%s  decay=%.2f  last_used=%s\n",
		p.Record.ID, p.Record.Layer, p.Record.Scope, p.Record.Status, p.Record.Decay, p.Record.LastUsed)
	fmt.Fprintf(&b, "title   %s\n", p.Record.Title)
	fmt.Fprintf(&b, "file    %s\n", p.Record.File)

	renderLinksRows(&b, "OUTBOUND (this → others)", p.Outbound)
	renderLinksRows(&b, "INBOUND (others → this)", p.Inbound)
	if p.Related != nil {
		fmt.Fprintln(&b, "\nRELATED (--related)")
		fmt.Fprintln(&b, "  same-scope")
		if len(p.Related.SameScope) == 0 {
			fmt.Fprintln(&b, "    (none)")
		}
		for _, id := range p.Related.SameScope {
			fmt.Fprintf(&b, "    %s\n", describeRecordRef(byID, id))
		}
		fmt.Fprintln(&b, "  shared-tags")
		if len(p.Related.SharedTags) == 0 {
			fmt.Fprintln(&b, "    (none)")
		}
		for _, s := range p.Related.SharedTags {
			fmt.Fprintf(&b, "    %s  (overlap %.2f)\n", describeRecordRef(byID, s.ID), s.Overlap)
		}
	}
	return b.String()
}

func lastUsedStr(r store.Record) string {
	if s := strField(r.Front, "last_used"); s != "" {
		return s
	}
	if s := strField(r.Front, "created"); s != "" {
		return s
	}
	return "—"
}

func resolveLinksTarget(recs []store.Record, q string) (store.Record, error) {
	for _, r := range recs {
		if r.ID == q {
			return r, nil
		}
	}
	if len(q) < 6 {
		return store.Record{}, &Error{Code: 2, Msg: fmt.Sprintf("prefix %q สั้นเกินไป (ต้อง ≥ 6 ตัวอักษร)", q)}
	}
	var matches []store.Record
	for _, r := range recs {
		if strings.HasPrefix(r.ID, q) {
			matches = append(matches, r)
		}
	}
	switch len(matches) {
	case 0:
		return store.Record{}, fmt.Errorf("%w: %s", ErrLinksNotFound, q)
	case 1:
		return matches[0], nil
	default:
		return store.Record{}, &LinksAmbiguousError{Query: q, Candidates: matches}
	}
}

func buildLinksGraph(recs []store.Record, mentions bool) *linksGraph {
	g := &linksGraph{byID: map[string]*linksNode{}}
	for i := range recs {
		r := recs[i]
		g.byID[r.ID] = &linksNode{rec: r, out: LinksOutboundAll(r, mentions)}
		g.order = append(g.order, r.ID)
	}
	for _, id := range g.order {
		for _, ref := range g.byID[id].out {
			if t := g.byID[ref.ID]; t != nil {
				t.in = append(t.in, LinkRef{
					Kind: linksInvertKind(ref.Kind), ID: id, Line: ref.Line, More: ref.More,
				})
			}
		}
	}
	return g
}

// LinksOutboundAll extracts direct outbound edges of r, plus bare ID mentions
// when mentions is true.
func LinksOutboundAll(r store.Record, mentions bool) []LinkRef {
	out := linksOutbound(r)
	if !mentions {
		return out
	}
	return append(out, linksMentions(r)...)
}

func linksOutbound(r store.Record) []LinkRef {
	var out []LinkRef
	add := func(kind, id string) {
		if linksIDRe.MatchString(id) {
			out = append(out, LinkRef{Kind: kind, ID: id})
		}
	}
	add("supersedes", strField(r.Front, "supersedes"))
	add("superseded-by", strField(r.Front, "superseded_by"))
	add("promoted-from", strField(r.Front, "promoted_from"))
	add("compacted-into", strField(r.Front, "compacted_into"))
	if cs, ok := r.Front["contradicts"].([]string); ok {
		for _, c := range cs {
			add("contradicts", c)
		}
	}
	if ev, ok := r.Front["evidence"].([]string); ok {
		for _, e := range ev {
			add("evidence", e)
		}
	}
	if rel, ok := r.Front["related"].([]string); ok {
		for _, id := range rel {
			add("related", id)
		}
	}
	first := map[string]int{}
	count := map[string]int{}
	var order []string
	for i, line := range strings.Split(r.Body, "\n") {
		for _, m := range linksBodyRe.FindAllStringSubmatch(line, -1) {
			id := m[1]
			if _, seen := first[id]; !seen {
				first[id] = i + 1
				order = append(order, id)
			}
			count[id]++
		}
	}
	for _, id := range order {
		out = append(out, LinkRef{Kind: "body-ref", ID: id, Line: first[id], More: count[id] - 1})
	}
	return out
}

func linksMentions(r store.Record) []LinkRef {
	first := map[string]int{}
	count := map[string]int{}
	var order []string
	for i, line := range strings.Split(r.Body, "\n") {
		line = linksBodyRe.ReplaceAllStringFunc(line, func(m string) string {
			return strings.Repeat(" ", len(m))
		})
		for _, m := range linksMentionRe.FindAllString(line, -1) {
			if m == r.ID {
				continue
			}
			if _, seen := first[m]; !seen {
				first[m] = i + 1
				order = append(order, m)
			}
			count[m]++
		}
	}
	out := make([]LinkRef, 0, len(order))
	for _, id := range order {
		out = append(out, LinkRef{Kind: "mention", ID: id, Line: first[id], More: count[id] - 1})
	}
	return out
}

func linksInvertKind(kind string) string {
	switch kind {
	case "supersedes", "superseded-by":
		return "superseded-by"
	case "promoted-from":
		return "promoted-to"
	case "contradicts":
		return "contradicted-by"
	default:
		return kind
	}
}

func appendSupersedeChain(dst []LinkRef, g *linksGraph, node *linksNode, dir string, depth int) []LinkRef {
	if node == nil || depth <= 1 {
		return dst
	}
	seen := map[string]bool{node.rec.ID: true}
	var frontier []string
	if dir == "out" {
		for _, ref := range node.out {
			if ref.Kind == "supersedes" || ref.Kind == "superseded-by" {
				frontier = append(frontier, ref.ID)
				seen[ref.ID] = true
			}
		}
	} else {
		for _, ref := range node.in {
			if ref.Kind == "superseded-by" {
				frontier = append(frontier, ref.ID)
				seen[ref.ID] = true
			}
		}
	}
	for d := 2; d <= depth; d++ {
		var next []string
		for _, cur := range frontier {
			var ids []string
			if dir == "out" {
				if n := g.byID[cur]; n != nil {
					for _, ref := range n.out {
						if ref.Kind == "supersedes" || ref.Kind == "superseded-by" {
							ids = append(ids, ref.ID)
						}
					}
				}
			} else if n := g.byID[cur]; n != nil {
				for _, ref := range n.in {
					if ref.Kind == "superseded-by" {
						ids = append(ids, ref.ID)
					}
				}
			}
			for _, id := range ids {
				if seen[id] || id == node.rec.ID {
					continue
				}
				seen[id] = true
				next = append(next, id)
				kind := "supersedes"
				if dir == "in" {
					kind = "superseded-by"
				}
				dst = append(dst, LinkRef{Kind: kind, ID: id, Depth: d})
			}
		}
		frontier = next
		if len(frontier) == 0 {
			break
		}
	}
	return dst
}

// RelatedRecords picks same-scope records (scan order, excluding self, cap 10)
// and the top-10 tag-jaccard neighbours.
func RelatedRecords(recs []store.Record, self store.Record) *LinksRelated {
	rel := &LinksRelated{}
	for _, r := range recs {
		if r.ID == self.ID {
			continue
		}
		if r.Scope == self.Scope && len(rel.SameScope) < 10 {
			rel.SameScope = append(rel.SameScope, r.ID)
		}
	}
	selfTags := map[string]bool{}
	for _, t := range self.Tags {
		selfTags[t] = true
	}
	type scored struct {
		id    string
		score float64
	}
	var shared []scored
	for _, r := range recs {
		if r.ID == self.ID || len(selfTags) == 0 || len(r.Tags) == 0 {
			continue
		}
		union := map[string]bool{}
		for t := range selfTags {
			union[t] = true
		}
		inter := 0
		for _, t := range r.Tags {
			if selfTags[t] {
				inter++
			}
			union[t] = true
		}
		if inter == 0 {
			continue
		}
		shared = append(shared, scored{r.ID, float64(inter) / float64(len(union))})
	}
	sort.SliceStable(shared, func(i, j int) bool { return shared[i].score > shared[j].score })
	for i, s := range shared {
		if i == 10 {
			break
		}
		rel.SharedTags = append(rel.SharedTags, LinksSharedTags{ID: s.id, Overlap: s.score})
	}
	return rel
}

func linksRows(g *linksGraph, refs []LinkRef) []LinkRow {
	rows := make([]LinkRow, 0, len(refs))
	for _, ref := range refs {
		row := LinkRow{Kind: ref.Kind, ID: ref.ID, Line: ref.Line, More: ref.More, Depth: ref.Depth}
		if n := g.byID[ref.ID]; n != nil {
			row.Exists = true
			row.File = n.rec.Rel
			row.Title = n.rec.Title
			row.OtherRefs = len(n.out) + len(n.in)
			row.Layer = n.rec.Layer
			row.Scope = n.rec.Scope
		}
		rows = append(rows, row)
	}
	return rows
}

func renderLinksRows(b *strings.Builder, header string, rows []LinkRow) {
	fmt.Fprintf(b, "\n%s\n", header)
	if len(rows) == 0 {
		fmt.Fprintln(b, "  (none)")
		return
	}
	for _, row := range rows {
		indent := strings.Repeat("  ", 1+max(0, row.Depth-1))
		var note string
		if row.Exists {
			note = fmt.Sprintf("[%s/%s]", row.Layer, row.Scope)
			if row.Kind == "body-ref" || row.Kind == "mention" {
				note += fmt.Sprintf("  (line %d", row.Line)
				if row.More > 0 {
					note += fmt.Sprintf(", +%d more", row.More)
				}
				note += ")"
			} else {
				title := row.Title
				if title == "" {
					title = row.ID
				}
				note += "  " + title
				if row.Depth > 1 {
					note += fmt.Sprintf("  (depth %d)", row.Depth)
				}
			}
		} else {
			note = "DANGLING (not found)"
		}
		fmt.Fprintf(b, "%s%-15s%-19s%s\n", indent, row.Kind, row.ID, note)
	}
}

func describeRecordRef(byID map[string]store.Record, id string) string {
	if r, ok := byID[id]; ok {
		title := r.Title
		if title == "" {
			title = id
		}
		return fmt.Sprintf("%s  [%s/%s]  %s", id, r.Layer, r.Scope, title)
	}
	return id + "  DANGLING (not found)"
}
