package domain

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atomsbaza/my-memory-engine/internal/store"
)

func initTransferHome(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{".memory", "lessons", "decisions", "knowledge", "projects", "rules"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestExportSkipsPrivateAndQuarantineByDefault(t *testing.T) {
	root := initTransferHome(t)
	if _, err := Add(root, store.Record{Layer: "lesson", Scope: "global", Body: "public internal lesson"}, AddOptions{NoCommit: true, Created: "2026-12-02"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(root, store.Record{Layer: "lesson", Scope: "global", Body: "secret private lesson"}, AddOptions{NoCommit: true, Sensitivity: "private", Created: "2026-12-02"}); err != nil {
		t.Fatal(err)
	}
	// Write a quarantine record directly.
	qRec := "---\nid: lesson.deadbeef\nlayer: lesson\nscope: global\nstatus: active\nsensitivity: quarantine\ncreated: 2026-12-02\nsource: test\nsummary: Quarantined\n---\n\nquarantined body\n"
	if err := os.WriteFile(filepath.Join(root, "lessons", "q.md"), []byte(qRec), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	res, err := Export(root, ExportOptions{Format: "jsonl"}, &buf)
	if err != nil {
		t.Fatalf("Export default: %v", err)
	}
	if res.Count != 1 || res.SkippedPrivate != 2 {
		t.Fatalf("expected Count=1 SkippedPrivate=2, got %+v", res)
	}
	if strings.Contains(buf.String(), "secret private lesson") || strings.Contains(buf.String(), "quarantined body") {
		t.Fatalf("private/quarantine leaked into default export:\n%s", buf.String())
	}

	buf.Reset()
	resPriv, err := Export(root, ExportOptions{Format: "jsonl", IncludePrivate: true}, &buf)
	if err != nil {
		t.Fatalf("Export IncludePrivate: %v", err)
	}
	if resPriv.Count != 2 || resPriv.SkippedPrivate != 1 {
		t.Fatalf("expected Count=2 SkippedPrivate=1 (quarantine still excluded), got %+v", resPriv)
	}
}

func TestExportImportJSONLRoundTripAndConflicts(t *testing.T) {
	src := initTransferHome(t)
	r1, err := Add(src, store.Record{
		Layer: "lesson", Scope: "project:Alpha", Body: "always verify migrations before deploy",
	}, AddOptions{NoCommit: true, Tags: []string{"db"}, Created: "2026-12-02"})
	if err != nil {
		t.Fatal(err)
	}

	var jsonl bytes.Buffer
	if _, err := Export(src, ExportOptions{Format: "jsonl"}, &jsonl); err != nil {
		t.Fatal(err)
	}

	dst := initTransferHome(t)

	// Dry-run must not write records.
	dryRes, err := Import(dst, bytes.NewReader(jsonl.Bytes()), ImportOptions{Format: "jsonl", Apply: false})
	if err != nil {
		t.Fatalf("Import dry-run: %v", err)
	}
	if !dryRes.DryRun || dryRes.Added != 1 {
		t.Fatalf("expected DryRun=true Added=1, got %+v", dryRes)
	}
	if recs, _ := store.Scan(dst); len(recs) != 0 {
		t.Fatalf("dry-run wrote %d records", len(recs))
	}

	// Apply writes record; second apply skips idempotently.
	appRes, err := Import(dst, bytes.NewReader(jsonl.Bytes()), ImportOptions{Format: "jsonl", Apply: true, NoCommit: true})
	if err != nil {
		t.Fatalf("Import apply: %v", err)
	}
	if appRes.Added != 1 {
		t.Fatalf("expected Added=1, got %+v", appRes)
	}
	dupRes, err := Import(dst, bytes.NewReader(jsonl.Bytes()), ImportOptions{Format: "jsonl", Apply: true, NoCommit: true})
	if err != nil {
		t.Fatalf("Import idempotent: %v", err)
	}
	if dupRes.Skipped != 1 || dupRes.Added != 0 {
		t.Fatalf("expected Skipped=1 Added=0, got %+v", dupRes)
	}

	// Conflict with modified body on same ID: overwrite vs supersede.
	modLine := strings.ReplaceAll(jsonl.String(), "always verify migrations before deploy", "always verify and backup migrations before deploy")
	ovRes, err := Import(dst, strings.NewReader(modLine), ImportOptions{Format: "jsonl", Apply: true, OnConflict: "overwrite", NoCommit: true})
	if err != nil || ovRes.Overwritten != 1 {
		t.Fatalf("expected Overwritten=1, got %+v (err=%v)", ovRes, err)
	}

	modLine2 := strings.ReplaceAll(jsonl.String(), "always verify migrations before deploy", "always run dry-run migration first")
	supRes, err := Import(dst, strings.NewReader(modLine2), ImportOptions{Format: "jsonl", Apply: true, OnConflict: "supersede", NoCommit: true})
	if err != nil || supRes.Superseded != 1 {
		t.Fatalf("expected Superseded=1, got %+v (err=%v)", supRes, err)
	}
	recs, _ := store.Scan(dst)
	if len(recs) != 2 {
		t.Fatalf("expected 2 records after supersede (old+new), got %d", len(recs))
	}
	foundOldSup := false
	for _, rec := range recs {
		if rec.ID == r1.ID && rec.Status == "superseded" {
			foundOldSup = true
		}
	}
	if !foundOldSup {
		t.Fatalf("expected %s to become superseded", r1.ID)
	}

	// Secret guard blocks unsafe payload (concatenated so gitleaks does not flag source).
	badJSONL := `{"schema_version":1,"id":"lesson.bad00001","front":{"id":"lesson.bad00001","layer":"lesson","scope":"global","status":"active","sensitivity":"internal","created":"2026-12-02"},"body":"leak ghp_` + `1234567890abcdefghij1234567890abcdef"}` + "\n"
	blkRes, err := Import(dst, strings.NewReader(badJSONL), ImportOptions{Format: "jsonl", Apply: true, NoCommit: true})
	if err != nil {
		t.Fatalf("Import guard check err: %v", err)
	}
	if blkRes.Blocked != 1 {
		t.Fatalf("expected Blocked=1 for secret leak, got %+v", blkRes)
	}

	// Knowledge layer lands in knowledge/ (not knowledges/), and in-batch duplicate is skipped.
	knowLine := `{"schema_version":1,"id":"knowledge.1234abcd","front":{"id":"knowledge.1234abcd","layer":"knowledge","scope":"global","tags":["arch"],"status":"active","sensitivity":"internal","created":"2026-12-02"},"body":"canonical architecture note"}` + "\n"
	dupBatch := knowLine + knowLine
	batchRes, err := Import(dst, strings.NewReader(dupBatch), ImportOptions{Format: "jsonl", Apply: true, NoCommit: true})
	if err != nil {
		t.Fatalf("Import knowledge batch: %v", err)
	}
	if batchRes.Added != 1 || batchRes.Skipped != 1 {
		t.Fatalf("expected Added=1 Skipped=1 for in-batch duplicate, got %+v", batchRes)
	}
	if matches, _ := filepath.Glob(filepath.Join(dst, "knowledge", "*.md")); len(matches) != 1 {
		t.Fatalf("expected knowledge record under knowledge/, got %v", matches)
	}

	// Unknown / traversal layer is blocked.
	evilLayer := `{"schema_version":1,"id":"lesson.evil0001","front":{"id":"lesson.evil0001","layer":"../../evil","scope":"global","status":"active","sensitivity":"internal","created":"2026-12-02"},"body":"evil"}` + "\n"
	evilRes, err := Import(dst, strings.NewReader(evilLayer), ImportOptions{Format: "jsonl", Apply: true, NoCommit: true})
	if err != nil || evilRes.Blocked != 1 {
		t.Fatalf("expected Blocked=1 for traversal layer, got %+v err=%v", evilRes, err)
	}
}

func TestExportImportBundleChecksumAndTraversal(t *testing.T) {
	src := initTransferHome(t)
	if _, err := Add(src, store.Record{Layer: "decision", Scope: "global", Body: "use postgresql 17"}, AddOptions{NoCommit: true, Created: "2026-12-02"}); err != nil {
		t.Fatal(err)
	}
	var bundle bytes.Buffer
	if _, err := Export(src, ExportOptions{Format: "bundle"}, &bundle); err != nil {
		t.Fatalf("Export bundle: %v", err)
	}

	dst := initTransferHome(t)
	res, err := Import(dst, bytes.NewReader(bundle.Bytes()), ImportOptions{Format: "bundle", Apply: true, NoCommit: true})
	if err != nil || res.Added != 1 {
		t.Fatalf("Import bundle: %+v err=%v", res, err)
	}

	// Path traversal tar entry must be rejected.
	var evilBuf bytes.Buffer
	gw := gzip.NewWriter(&evilBuf)
	tw := tar.NewWriter(gw)
	_ = tw.WriteHeader(&tar.Header{Name: "../evil.md", Mode: 0o644, Size: 4})
	_, _ = tw.Write([]byte("evil"))
	_ = tw.Close()
	_ = gw.Close()
	if _, err := Import(dst, bytes.NewReader(evilBuf.Bytes()), ImportOptions{Format: "bundle"}); err == nil {
		t.Fatalf("expected path traversal error")
	}
}
