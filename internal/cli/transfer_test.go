package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIExportImportRoundTrip(t *testing.T) {
	srcHome := t.TempDir()
	dstHome := t.TempDir()
	tmp := t.TempDir()

	run := func(home string, args ...string) (int, string) {
		var out, errBuf bytes.Buffer
		code := Main(append([]string{"--home", home}, args...), &out, &errBuf)
		return code, out.String() + errBuf.String()
	}

	if code, out := run(srcHome, "init"); code != ExitOK {
		t.Fatalf("init src failed (%d): %s", code, out)
	}
	if code, out := run(dstHome, "init"); code != ExitOK {
		t.Fatalf("init dst failed (%d): %s", code, out)
	}

	bodyFile := filepath.Join(tmp, "note.md")
	if err := os.WriteFile(bodyFile, []byte("always test cli export import roundtrip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := run(srcHome, "add", "--no-commit", "--layer", "lesson", "--scope", "global", "--file", bodyFile); code != ExitOK {
		t.Fatalf("add failed (%d): %s", code, out)
	}

	jsonlPath := filepath.Join(tmp, "mem.jsonl")
	if code, out := run(srcHome, "export", "--format", "jsonl", "-o", jsonlPath); code != ExitOK || !strings.Contains(out, "exported 1 records") {
		t.Fatalf("export jsonl failed (%d): %s", code, out)
	}

	bundlePath := filepath.Join(tmp, "mem.tar.gz")
	if code, out := run(srcHome, "export", "--format", "bundle", "-o", bundlePath); code != ExitOK || !strings.Contains(out, "exported 1 records") {
		t.Fatalf("export bundle failed (%d): %s", code, out)
	}

	if code, out := run(srcHome, "export", "--format", "md", "-o", "-"); code != ExitOK || !strings.Contains(out, "always test cli export import roundtrip") {
		t.Fatalf("export md failed (%d): %s", code, out)
	}

	// Dry-run import jsonl.
	if code, out := run(dstHome, "import", "jsonl", "--path", jsonlPath); code != ExitOK || !strings.Contains(out, "dry-run") || !strings.Contains(out, "added=1") {
		t.Fatalf("import jsonl dry-run failed (%d): %s", code, out)
	}

	// Apply import bundle.
	if code, out := run(dstHome, "import", "bundle", "--path", bundlePath, "--apply", "--no-commit"); code != ExitOK || !strings.Contains(out, "added=1") {
		t.Fatalf("import bundle apply failed (%d): %s", code, out)
	}

	// Verify imported home is clean.
	if code, out := run(dstHome, "verify"); code != ExitOK {
		t.Fatalf("verify dstHome failed (%d): %s", code, out)
	}
}
