package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
	"github.com/atomsbaza/my-memory-engine/internal/ext"
	"github.com/atomsbaza/my-memory-engine/internal/store"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func (s *server) handleLinks(_ context.Context, _ *mcpsdk.CallToolRequest, in LinksArgs) (*mcpsdk.CallToolResult, any, error) {
	if strings.TrimSpace(in.ID) == "" {
		return result("", "ต้องส่ง id", true)
	}
	depth := in.Depth
	if depth == 0 {
		depth = 1
	}
	if depth < 1 || depth > domain.MaxLinksDepth {
		return result("", fmt.Sprintf("depth ต้องอยู่ระหว่าง 1 ถึง %d", domain.MaxLinksDepth), true)
	}
	recs, err := s.scan()
	if err != nil {
		return result("", err.Error(), true)
	}
	payload, err := domain.BuildLinks(recs, in.ID, domain.LinksOptions{
		Depth:    depth,
		Related:  in.Related,
		Mentions: in.Mentions,
	})
	if err != nil {
		var amb *domain.LinksAmbiguousError
		if errors.As(err, &amb) {
			var b strings.Builder
			fmt.Fprintf(&b, "%s\ncandidates:\n", amb.Error())
			for _, m := range amb.Candidates {
				fmt.Fprintf(&b, "  %s  [%s/%s] %s\n", m.ID, m.Layer, m.Scope, m.Title)
			}
			return result("", b.String(), true)
		}
		if errors.Is(err, domain.ErrLinksNotFound) {
			return result("", "mem: ไม่พบ record: "+in.ID, true)
		}
		return result("", err.Error(), true)
	}
	if in.JSON {
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(payload); err != nil {
			return result("", err.Error(), true)
		}
		return result(b.String(), "", false)
	}
	return result(domain.FormatLinksText(payload, recs), "", false)
}

func (s *server) handleSupersede(_ context.Context, _ *mcpsdk.CallToolRequest, in SupersedeArgs) (*mcpsdk.CallToolResult, any, error) {
	if strings.TrimSpace(in.OldID) == "" || strings.TrimSpace(in.WithID) == "" {
		return result("", "ต้องระบุทั้ง old_id และ with_id", true)
	}
	if err := domain.Supersede(s.root, in.OldID, in.WithID); err != nil {
		return result("", err.Error(), true)
	}
	return result(fmt.Sprintf("%s -> superseded by %s", in.OldID, in.WithID), "", false)
}

func (s *server) handleReview(_ context.Context, _ *mcpsdk.CallToolRequest, in ReviewArgs) (*mcpsdk.CallToolResult, any, error) {
	days := domain.DefaultStaleDays
	if in.Days != nil {
		days = *in.Days
	}
	if days < 0 {
		return result("", "days ต้อง >= 0", true)
	}
	if in.Limit < 0 {
		return result("", "limit ต้อง >= 0", true)
	}
	if in.Stale {
		if strings.TrimSpace(in.ID) != "" {
			return result("", "review stale ไม่รับ id", true)
		}
		entries, err := domain.StaleReport(s.root, days)
		if err != nil {
			return result("", err.Error(), true)
		}
		rows := entries
		if in.Limit > 0 && len(rows) > in.Limit {
			rows = rows[:in.Limit]
		}
		if in.JSON {
			if rows == nil {
				rows = []domain.StaleEntry{}
			}
			var b strings.Builder
			enc := json.NewEncoder(&b)
			enc.SetIndent("", "  ")
			enc.SetEscapeHTML(false)
			if err := enc.Encode(rows); err != nil {
				return result("", err.Error(), true)
			}
			return result(b.String(), "", false)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "stale: %d record(s) ไม่ถูกใช้ ≥ %d วัน (last_used หรือ created)\n", len(entries), days)
		if len(rows) == 0 {
			fmt.Fprintln(&b, "  (none)")
		}
		for _, en := range rows {
			fmt.Fprintf(&b, "%s  %s/%s  days=%d  decay=%.2f  %s  %s\n",
				en.ID, en.Layer, en.Scope, en.Days, en.Decay, en.Title, en.File)
		}
		return result(b.String(), "", false)
	}

	if strings.TrimSpace(in.ID) == "" {
		return result("", "ต้องระบุ id (หรือ stale=true)", true)
	}
	if len(in.Evidence) == 0 {
		return result("", `review ต้องมี evidence เช่น ["reviewed: อ่านแล้ว ปลอดภัย"]`, true)
	}
	recs, err := s.scan()
	if err != nil {
		return result("", err.Error(), true)
	}
	full := in.ID
	var matches []store.Record
	for _, r := range recs {
		if strings.HasPrefix(r.ID, in.ID) {
			matches = append(matches, r)
		}
	}
	if len(matches) == 1 {
		full = matches[0].ID
	}
	if err := domain.Review(s.root, in.ID, in.Evidence); err != nil {
		return result("", err.Error(), true)
	}
	s.logEvent(map[string]any{
		"t": nowStamp(), "type": "review", "id": full,
		"agent": s.agentRow(), "session": "-",
	})
	return result(fmt.Sprintf("%s\treviewed", full), "", false)
}

type mcpMaintainReport struct {
	DryRun             bool     `json:"dry_run"`
	Problems           []string `json:"problems"`
	Warnings           []string `json:"warnings"`
	Compacted          int      `json:"compacted"`
	CompactCandidates  int      `json:"compact_candidates"`
	Archived           int      `json:"archived"`
	ArchiveCandidates  int      `json:"archive_candidates"`
	PromoteCandidates  int      `json:"promote_candidates"`
	AutoLinked         int      `json:"auto_linked"`
	AutoLinkCandidates int      `json:"auto_link_candidates"`
	ExtVaults          int      `json:"ext_vaults"`
	ExtUpdated         int      `json:"ext_updated"`
}

func (s *server) handleMaintain(_ context.Context, _ *mcpsdk.CallToolRequest, in MaintainArgs) (*mcpsdk.CallToolResult, any, error) {
	dry := true
	if in.DryRun != nil {
		dry = *in.DryRun
	}
	probs, warns, verr := domain.Verify(s.root)
	if verr != nil {
		return result("", verr.Error(), true)
	}
	compRes, cerr := domain.Compact(s.root, domain.CompactOptions{Days: 7, MinGroup: 3, DryRun: dry})
	if cerr != nil {
		return result("", cerr.Error(), true)
	}
	archRes, aerr := domain.Archive(s.root, domain.ArchiveOptions{Threshold: 0.15, DryRun: dry})
	if aerr != nil {
		return result("", aerr.Error(), true)
	}
	promRes, perr := domain.Promote(s.root, domain.PromoteOptions{MinUses: 3, DryRun: true})
	if perr != nil {
		return result("", perr.Error(), true)
	}
	linkRes, lerr := domain.AutoLink(s.root, domain.AutoLinkOptions{DryRun: dry})
	if lerr != nil {
		return result("", lerr.Error(), true)
	}

	var extRes ext.ReindexResult
	if !dry {
		if rerr := domain.ReindexRoot(s.root); rerr != nil {
			return result("", rerr.Error(), true)
		}
		cfg, cfgErr := ext.LoadConfig(s.root)
		if cfgErr != nil {
			return result("", cfgErr.Error(), true)
		}
		if len(cfg.Vaults) > 0 {
			var eerr error
			extRes, eerr = ext.Reindex(s.root, "")
			if eerr != nil {
				return result("", eerr.Error(), true)
			}
		}
	}

	rep := mcpMaintainReport{
		DryRun:             dry,
		Problems:           probs,
		Warnings:           warns,
		Compacted:          len(compRes.Written),
		CompactCandidates:  len(compRes.Groups),
		Archived:           len(archRes.Moved),
		ArchiveCandidates:  len(archRes.Candidates),
		PromoteCandidates:  len(promRes.Candidates),
		AutoLinked:         linkRes.Updated,
		AutoLinkCandidates: len(linkRes.Candidates),
		ExtVaults:          extRes.Vaults,
		ExtUpdated:         extRes.Updated,
	}
	if rep.Problems == nil {
		rep.Problems = []string{}
	}
	if rep.Warnings == nil {
		rep.Warnings = []string{}
	}

	if in.JSON {
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return result("", err.Error(), true)
		}
		return result(b.String(), "", len(rep.Problems) > 0)
	}
	mode := "apply"
	if dry {
		mode = "dry-run"
	}
	summary := fmt.Sprintf("maintain (%s): problems=%d warnings=%d · compact=%d/%d · archive=%d/%d · promote-candidates=%d · auto-link=%d/%d · ext-updated=%d",
		mode, len(rep.Problems), len(rep.Warnings),
		rep.Compacted, rep.CompactCandidates,
		rep.Archived, rep.ArchiveCandidates,
		rep.PromoteCandidates,
		rep.AutoLinked, rep.AutoLinkCandidates,
		rep.ExtUpdated)
	return result(summary, "", len(rep.Problems) > 0)
}

func (s *server) handleExtSearch(_ context.Context, _ *mcpsdk.CallToolRequest, in ExtSearchArgs) (*mcpsdk.CallToolResult, any, error) {
	q := strings.TrimSpace(in.Query)
	if q == "" {
		return result("", "ต้องระบุ query", true)
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 10
	}
	hits, err := ext.Search(s.root, q, in.Vault, limit)
	if err != nil {
		return result("", err.Error(), true)
	}
	if in.JSON {
		if hits == nil {
			hits = []ext.Hit{}
		}
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetIndent("", "  ")
		if err := enc.Encode(hits); err != nil {
			return result("", err.Error(), true)
		}
		return result(b.String(), "", false)
	}
	if len(hits) == 0 {
		return result("(ไม่พบ)", "", false)
	}
	var b strings.Builder
	for _, h := range hits {
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", h.Vault, h.RelPath, h.Heading, h.Snippet)
	}
	return result(b.String(), "", false)
}
