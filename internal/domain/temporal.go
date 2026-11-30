package domain

import (
	"fmt"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/store"
)

// ValidateAsOf checks that asOf is either empty or a valid YYYY-MM-DD date.
func ValidateAsOf(asOf string) error {
	if asOf == "" {
		return nil
	}
	if len(asOf) != 10 {
		return fmt.Errorf("--as-of ต้องเป็นรูปแบบ YYYY-MM-DD (ได้ %q)", asOf)
	}
	if _, err := time.Parse("2006-01-02", asOf); err != nil {
		return fmt.Errorf("--as-of วันที่ไม่ถูกต้อง %q: %w", asOf, err)
	}
	return nil
}

// FilterAsOf returns records valid at point-in-time asOf (YYYY-MM-DD) using
// half-open validity windows [valid_from/created, valid_to/superseded_at).
func FilterAsOf(recs []store.Record, asOf string, includeInactive bool) []store.Record {
	if asOf == "" {
		return recs
	}
	byID := make(map[string]store.Record, len(recs))
	for _, r := range recs {
		if r.ID != "" {
			byID[r.ID] = r
		}
	}

	out := make([]store.Record, 0, len(recs))
	for _, r := range recs {
		if !includeInactive && r.Status != "active" && r.Status != "superseded" {
			continue
		}
		start := strField(r.Front, "valid_from")
		if start == "" {
			start = r.Created
		}
		if start != "" && start > asOf {
			continue
		}

		end := strField(r.Front, "valid_to")
		if end == "" && r.Status == "superseded" {
			if sb := strField(r.Front, "superseded_by"); sb != "" {
				if repl, ok := byID[sb]; ok {
					end = strField(repl.Front, "valid_from")
					if end == "" {
						end = repl.Created
					}
				}
			}
		}
		if r.Status == "superseded" && end == "" && !includeInactive {
			continue
		}
		if end != "" && end <= asOf {
			continue
		}
		if r.Expires != "" && r.Expires != "none" && r.Expires < asOf {
			continue
		}
		out = append(out, r)
	}
	return out
}

// ExpiredAsOf checks handoff expiry against asOf (or today when asOf is empty).
func ExpiredAsOf(r store.Record, asOf string) bool {
	if asOf == "" {
		return Expired(r)
	}
	return r.Expires != "" && r.Expires != "none" && r.Expires < asOf
}
