package domain

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/codec"
	"github.com/atomsbaza/my-memory-engine/internal/schema"
	"github.com/atomsbaza/my-memory-engine/internal/store"
	"github.com/atomsbaza/my-memory-engine/internal/version"
)

// ExportOptions controls `mem export`.
type ExportOptions struct {
	Format          string // jsonl (default) | bundle | md
	Scope           string
	Layers          []string
	IncludeInactive bool
	IncludePrivate  bool
}

// ExportRecord is one JSONL line in `mem export --format jsonl`.
type ExportRecord struct {
	SchemaVersion int            `json:"schema_version"`
	ID            string         `json:"id"`
	Rel           string         `json:"rel,omitempty"`
	Front         map[string]any `json:"front"`
	Body          string         `json:"body"`
	ContentSHA256 string         `json:"content_sha256"`
}

// BundleManifest is stored as `manifest.json` inside `.tar.gz` bundles.
type BundleManifest struct {
	SchemaVersion int               `json:"schema_version"`
	EngineVersion string            `json:"engine_version"`
	ExportedAt    string            `json:"exported_at"`
	Count         int               `json:"count"`
	Files         map[string]string `json:"files"`
}

// ExportResult summarises what Export wrote and skipped.
type ExportResult struct {
	Format          string
	Count           int
	SkippedPrivate  int
	SkippedInactive int
}

// ImportOptions controls `mem import jsonl|bundle`.
type ImportOptions struct {
	Format        string // jsonl | bundle
	Apply         bool
	OnConflict    string // skip (default) | overwrite | supersede
	ScopeOverride string
	NoCommit      bool
}

// ImportResult summarises what Import inspected or applied.
type ImportResult struct {
	DryRun      bool
	Total       int
	Added       int
	Skipped     int
	Overwritten int
	Superseded  int
	Blocked     int
	Warnings    []string
	Errors      []string
}

// Export writes filtered records from root to w in jsonl, bundle (.tar.gz), or md format.
func Export(root string, o ExportOptions, w io.Writer) (ExportResult, error) {
	format := strings.ToLower(strings.TrimSpace(o.Format))
	if format == "" {
		format = "jsonl"
	}
	if format != "jsonl" && format != "bundle" && format != "md" {
		return ExportResult{}, fmt.Errorf("domain: export: unsupported format %q (use jsonl | bundle | md)", o.Format)
	}

	recs, err := store.Scan(root)
	if err != nil {
		return ExportResult{}, fmt.Errorf("domain: export: %w", err)
	}
	sort.SliceStable(recs, func(i, j int) bool {
		if recs[i].Rel != recs[j].Rel {
			return recs[i].Rel < recs[j].Rel
		}
		return recs[i].ID < recs[j].ID
	})

	layerSet := map[string]bool{}
	for _, l := range o.Layers {
		if l = strings.TrimSpace(l); l != "" {
			layerSet[l] = true
		}
	}

	res := ExportResult{Format: format}
	var kept []store.Record
	for _, r := range recs {
		if r.Sensitivity == "quarantine" || (!o.IncludePrivate && r.Sensitivity == "private") {
			res.SkippedPrivate++
			continue
		}
		if !o.IncludeInactive && r.Status != "active" {
			res.SkippedInactive++
			continue
		}
		if o.Scope != "" && r.Scope != o.Scope && r.Scope != "global" && !strings.HasPrefix(r.Scope, "repo:") {
			continue
		}
		if len(layerSet) > 0 && !layerSet[r.Layer] {
			continue
		}
		kept = append(kept, r)
	}
	res.Count = len(kept)

	switch format {
	case "jsonl":
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		for _, r := range kept {
			er := ExportRecord{
				SchemaVersion: 1,
				ID:            r.ID,
				Rel:           r.Rel,
				Front:         r.Front,
				Body:          r.Body,
				ContentSHA256: ContentSHA256(r.Body),
			}
			if err := enc.Encode(er); err != nil {
				return res, fmt.Errorf("domain: export jsonl: %w", err)
			}
		}
	case "bundle":
		if err := writeExportBundle(kept, w); err != nil {
			return res, err
		}
	case "md":
		if _, err := fmt.Fprintf(w, "# my-memory export (%d records)\n\n", len(kept)); err != nil {
			return res, err
		}
		for _, r := range kept {
			title := titleOrID(r)
			tags := strings.Join(r.Tags, ", ")
			if tags == "" {
				tags = "-"
			}
			if _, err := fmt.Fprintf(w, "## %s (%s)\n- layer: `%s` · scope: `%s` · status: `%s` · created: `%s` · tags: `%s`\n\n%s\n\n---\n\n",
				title, r.ID, r.Layer, r.Scope, r.Status, r.Created, tags, strings.TrimSpace(r.Body)); err != nil {
				return res, err
			}
		}
	}
	return res, nil
}

func writeExportBundle(recs []store.Record, w io.Writer) error {
	gw := gzip.NewWriter(w)
	tw := tar.NewWriter(gw)
	now := time.Now().UTC()

	type fileEntry struct {
		rel  string
		data []byte
	}
	entries := make([]fileEntry, 0, len(recs))
	manifest := BundleManifest{
		SchemaVersion: 1,
		EngineVersion: version.Version,
		ExportedAt:    now.Format(time.RFC3339),
		Count:         len(recs),
		Files:         make(map[string]string, len(recs)),
	}
	for _, r := range recs {
		rel := r.Rel
		if rel == "" {
			rel = r.Layer + "s/" + r.ID + ".md"
		}
		data := []byte(codec.DumpFront(r.Front) + "\n" + strings.TrimLeft(r.Body, "\n"))
		sum := sha256.Sum256(data)
		manifest.Files[rel] = hex.EncodeToString(sum[:])
		entries = append(entries, fileEntry{rel: rel, data: data})
	}

	mBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	mBytes = append(mBytes, '\n')
	if err := writeTarBytes(tw, "manifest.json", mBytes, now); err != nil {
		return err
	}
	for _, ent := range entries {
		if err := writeTarBytes(tw, ent.rel, ent.data, now); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gw.Close()
}

func writeTarBytes(tw *tar.Writer, name string, data []byte, mod time.Time) error {
	hdr := &tar.Header{
		Name:    name,
		Mode:    0o644,
		Size:    int64(len(data)),
		ModTime: mod,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// Import reads records from r (jsonl or bundle) and applies or dry-runs them into root.
func Import(root string, r io.Reader, o ImportOptions) (ImportResult, error) {
	format := strings.ToLower(strings.TrimSpace(o.Format))
	if format != "jsonl" && format != "bundle" {
		return ImportResult{}, fmt.Errorf("domain: import: unsupported format %q (use jsonl | bundle)", o.Format)
	}
	conflict := strings.ToLower(strings.TrimSpace(o.OnConflict))
	if conflict == "" {
		conflict = "skip"
	}
	if conflict != "skip" && conflict != "overwrite" && conflict != "supersede" {
		return ImportResult{}, fmt.Errorf("domain: import: invalid --on-conflict %q (use skip | overwrite | supersede)", o.OnConflict)
	}

	incoming, err := parseImportStream(r, format)
	if err != nil {
		return ImportResult{}, err
	}

	sch, err := schema.LoadSchema(root)
	if err != nil {
		return ImportResult{}, fmt.Errorf("domain: import: schema: %w", err)
	}

	res := ImportResult{DryRun: !o.Apply, Total: len(incoming)}
	err = store.WithLock(root, func() error {
		recs, err := store.Scan(root)
		if err != nil {
			return fmt.Errorf("domain: import: %w", err)
		}
		byID := make(map[string]store.Record, len(recs))
		bySHA := make(map[string]store.Record, len(recs))
		for _, rec := range recs {
			if rec.ID != "" {
				byID[rec.ID] = rec
			}
			if sha := strField(rec.Front, "content_sha256"); sha != "" {
				bySHA[sha+"|"+rec.Layer+"|"+rec.Scope] = rec
			}
		}

		for idx, item := range incoming {
			fm := normalizeFront(item.Front)
			if item.ID != "" && strField(fm, "id") == "" {
				fm["id"] = item.ID
			}
			if o.ScopeOverride != "" {
				fm["scope"] = o.ScopeOverride
			}
			recID := strField(fm, "id")
			layer := strField(fm, "layer")
			scope := strField(fm, "scope")
			title := strField(fm, "title")
			body := item.Body
			if layer == "" || scope == "" {
				res.Blocked++
				res.Errors = append(res.Errors, fmt.Sprintf("item #%d (%s): missing layer or scope", idx+1, recID))
				continue
			}

			if gerr := store.GuardWith(&sch, body); gerr != nil {
				res.Blocked++
				res.Errors = append(res.Errors, fmt.Sprintf("item #%d (%s): %v", idx+1, recID, gerr))
				continue
			}

			bodySHA := ContentSHA256(body)
			fm["content_sha256"] = bodySHA

			if existing, ok := byID[recID]; ok && recID != "" {
				if strField(existing.Front, "content_sha256") == bodySHA {
					res.Skipped++
					continue
				}
				switch conflict {
				case "skip":
					res.Skipped++
				case "overwrite":
					if o.Apply {
						if werr := rewriteRecord(existing.Path, body, fm); werr != nil {
							return fmt.Errorf("domain: import overwrite %s: %w", recID, werr)
						}
					}
					res.Overwritten++
				case "supersede":
					newID := codec.MakeID(layer, scope, title, body)
					if newID == recID || byID[newID].ID != "" {
						newID = codec.MakeID(layer, scope, title, body+"|"+time.Now().UTC().Format(time.RFC3339Nano))
					}
					newFM := cloneFront(fm)
					newFM["id"] = newID
					newFM["supersedes"] = existing.ID
					if strField(newFM, "status") == "" {
						newFM["status"] = "active"
					}
					if o.Apply {
						oldFM := cloneFront(existing.Front)
						oldFM["status"] = "superseded"
						oldFM["superseded_by"] = newID
						if strField(oldFM, "valid_to") == "" {
							oldFM["valid_to"] = today()
						}
						if werr := rewriteRecord(existing.Path, existing.Body, oldFM); werr != nil {
							return fmt.Errorf("domain: import supersede rewrite %s: %w", existing.ID, werr)
						}
						if werr := writeImportRecord(root, layer, strField(newFM, "created"), title, body, newFM); werr != nil {
							return fmt.Errorf("domain: import supersede write %s: %w", newID, werr)
						}
					}
					res.Superseded++
				}
				continue
			}

			if _, dup := bySHA[bodySHA+"|"+layer+"|"+scope]; dup {
				res.Skipped++
				continue
			}

			if o.Apply {
				if recID == "" {
					fm["id"] = codec.MakeID(layer, scope, title, body)
				}
				if werr := writeImportRecord(root, layer, strField(fm, "created"), title, body, fm); werr != nil {
					return fmt.Errorf("domain: import write %s: %w", strField(fm, "id"), werr)
				}
			}
			res.Added++
		}

		if o.Apply && (res.Added+res.Overwritten+res.Superseded) > 0 {
			if rerr := ReindexRoot(root); rerr != nil {
				return fmt.Errorf("domain: import applied changes but reindex failed: %w", rerr)
			}
		}
		return nil
	})
	return res, err
}

func parseImportStream(r io.Reader, format string) ([]ExportRecord, error) {
	switch format {
	case "jsonl":
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
		var out []ExportRecord
		lineNo := 0
		for sc.Scan() {
			lineNo++
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var rec ExportRecord
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				return nil, fmt.Errorf("domain: import jsonl line %d: %w", lineNo, err)
			}
			out = append(out, rec)
		}
		if err := sc.Err(); err != nil {
			return nil, fmt.Errorf("domain: import jsonl: %w", err)
		}
		return out, nil
	case "bundle":
		return parseImportBundle(r)
	default:
		return nil, fmt.Errorf("unsupported format %q", format)
	}
}

func parseImportBundle(r io.Reader) ([]ExportRecord, error) {
	gr, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("domain: import bundle gzip: %w", err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)

	var manifest *BundleManifest
	rawFiles := map[string][]byte{}
	var order []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("domain: import bundle tar: %w", err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if err := validateTarPath(hdr.Name); err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(tr, 10*1024*1024))
		if err != nil {
			return nil, fmt.Errorf("domain: import bundle read %s: %w", hdr.Name, err)
		}
		clean := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if clean == "manifest.json" {
			var m BundleManifest
			if merr := json.Unmarshal(data, &m); merr != nil {
				return nil, fmt.Errorf("domain: import bundle manifest.json: %w", merr)
			}
			manifest = &m
			continue
		}
		rawFiles[clean] = data
		order = append(order, clean)
	}

	if manifest == nil {
		return nil, fmt.Errorf("domain: import bundle: missing manifest.json")
	}
	out := make([]ExportRecord, 0, len(order))
	for _, name := range order {
		data := rawFiles[name]
		expected, ok := manifest.Files[name]
		if !ok {
			return nil, fmt.Errorf("domain: import bundle: file %q not listed in manifest.json", name)
		}
		sum := sha256.Sum256(data)
		actual := hex.EncodeToString(sum[:])
		if actual != expected {
			return nil, fmt.Errorf("domain: import bundle: checksum mismatch for %s (expected %s, got %s)", name, expected, actual)
		}
		fm, body, perr := codec.ParseFront(string(data))
		if perr != nil {
			return nil, fmt.Errorf("domain: import bundle parse %s: %w", name, perr)
		}
		out = append(out, ExportRecord{
			SchemaVersion: 1,
			ID:            strField(fm, "id"),
			Rel:           name,
			Front:         fm,
			Body:          body,
			ContentSHA256: ContentSHA256(body),
		})
	}
	return out, nil
}

func validateTarPath(name string) error {
	if strings.Contains(name, "\\") || strings.HasPrefix(name, "/") {
		return fmt.Errorf("domain: import bundle: unsafe tar path %q", name)
	}
	clean := path.Clean(strings.TrimPrefix(name, "./"))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("domain: import bundle: path traversal rejected %q", name)
	}
	return nil
}

func normalizeFront(in map[string]any) codec.Frontmatter {
	out := make(codec.Frontmatter, len(in))
	listKeys := map[string]bool{"tags": true, "evidence": true, "related": true, "contradicts": true}
	intKeys := map[string]bool{"uses": true, "successes": true}
	floatKeys := map[string]bool{"confidence": true, "decay": true}
	for k, v := range in {
		if listKeys[k] {
			out[k] = evidenceStringsKey(in, k)
			continue
		}
		if intKeys[k] {
			switch tv := v.(type) {
			case float64:
				out[k] = int(tv)
				continue
			case string:
				if n, err := strconv.Atoi(strings.TrimSpace(tv)); err == nil {
					out[k] = n
					continue
				}
			}
		}
		if floatKeys[k] {
			switch tv := v.(type) {
			case string:
				if f, err := strconv.ParseFloat(strings.TrimSpace(tv), 64); err == nil {
					out[k] = f
					continue
				}
			case int:
				out[k] = float64(tv)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func writeImportRecord(root, layer, created, title, body string, fm codec.Frontmatter) error {
	if created == "" {
		created = today()
		fm["created"] = created
	}
	if title == "" {
		title = deriveAddTitle(body)
	}
	dir := layer + "s"
	name := codec.Filename(layer, created, title)
	target := filepath.Join(root, dir, name)
	for n := 2; ; n++ {
		if _, err := os.Stat(target); os.IsNotExist(err) {
			break
		}
		target = filepath.Join(root, dir, codec.FilenameN(layer, created, title, n))
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	text := codec.DumpFront(fm) + "\n" + strings.TrimLeft(body, "\n")
	return store.AtomicWrite(target, []byte(text))
}
