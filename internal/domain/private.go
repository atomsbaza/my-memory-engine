package domain

import (
	"slices"

	"github.com/atomsbaza/my-memory-engine/internal/priv"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

// IsPrivate reports a record marked private or holding an age ciphertext. Files
// are not validated on read, so any marking other than the known open ones
// ("Private", "[private]", …) counts as private.
func IsPrivate(r store.Record) bool {
	if r.Sensitivity == "private" || priv.IsEncrypted(r.Body) {
		return true
	}
	switch v, marked := r.Front["sensitivity"]; v {
	case "public", "internal", "quarantine":
		return false
	default:
		return marked
	}
}

// WithoutPrivate returns recs without the private ones. Whatever is put into a
// prompt without being asked for (the hooks, the generated instruction blocks)
// selects from this; search, show and context still reach every record.
func WithoutPrivate(recs []store.Record) []store.Record {
	return slices.DeleteFunc(slices.Clone(recs), IsPrivate)
}
