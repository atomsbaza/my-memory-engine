package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/atomsbaza/my-memory-engine/internal/version"
)

func buildTestTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, content := range files {
		hdr := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUpgradeCheckUpToDateAndAvailable(t *testing.T) {
	latestTag := "v9.9.9"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/atomsbaza/my-memory-engine/releases/latest" {
			fmt.Fprintf(w, `{"tag_name": %q}`, latestTag)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	origAPI := upgradeAPIBase
	upgradeAPIBase = srv.URL
	t.Cleanup(func() { upgradeAPIBase = origAPI })

	code, out, stderr := runMain(t, "", "upgrade", "--check")
	if code != ExitOK {
		t.Fatalf("upgrade --check exit = %d stderr=%q", code, stderr)
	}
	if !strings.Contains(out, "latest:  v9.9.9") || !strings.Contains(out, "update available") {
		t.Fatalf("unexpected --check output:\n%s", out)
	}

	latestTag = "v" + version.Version
	code, out, stderr = runMain(t, "", "upgrade", "--check")
	if code != ExitOK {
		t.Fatalf("upgrade --check current exit = %d stderr=%q", code, stderr)
	}
	if !strings.Contains(out, "up to date") {
		t.Fatalf("expected up to date:\n%s", out)
	}
}

func TestUpgradeExtractsAndReplacesVerifiedTarGz(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("tar.gz test runs on unix")
	}
	archiveName := fmt.Sprintf("mem_9.9.9_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	archiveBytes := buildTestTarGz(t, map[string][]byte{
		"mem":         []byte("#!/bin/sh\necho new-mem\n"),
		"mem-install": []byte("#!/bin/sh\necho new-install\n"),
		"README.md":   []byte("ignore me"),
	})
	sum := sha256.Sum256(archiveBytes)
	checksums := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), archiveName)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/atomsbaza/my-memory-engine/releases/latest":
			_, _ = w.Write([]byte(`{"tag_name": "v9.9.9"}`))
		case "/atomsbaza/my-memory-engine/releases/download/v9.9.9/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		case "/atomsbaza/my-memory-engine/releases/download/v9.9.9/" + archiveName:
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origAPI, origDL := upgradeAPIBase, upgradeDownloadBase
	upgradeAPIBase, upgradeDownloadBase = srv.URL, srv.URL
	t.Cleanup(func() { upgradeAPIBase, upgradeDownloadBase = origAPI, origDL })

	dir := t.TempDir()
	code, out, stderr := runMain(t, "", "upgrade", "--dir", dir)
	if code != ExitOK {
		t.Fatalf("upgrade failed (%d): stderr=%q out=%q", code, stderr, out)
	}
	if !strings.Contains(out, "upgraded mem") {
		t.Fatalf("unexpected upgrade output: %q", out)
	}
	gotMem, err := os.ReadFile(filepath.Join(dir, "mem"))
	if err != nil || string(gotMem) != "#!/bin/sh\necho new-mem\n" {
		t.Fatalf("installed mem mismatch (%v): %q", err, gotMem)
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err == nil {
		t.Fatal("README.md should not be installed into binary dir")
	}
}

func TestUpgradeRefusesChecksumMismatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("tar.gz test runs on unix")
	}
	archiveName := fmt.Sprintf("mem_9.9.9_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	archiveBytes := buildTestTarGz(t, map[string][]byte{"mem": []byte("tampered")})
	checksums := fmt.Sprintf("%s  %s\n", strings.Repeat("0", 64), archiveName)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/atomsbaza/my-memory-engine/releases/download/v9.9.9/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		case "/atomsbaza/my-memory-engine/releases/download/v9.9.9/" + archiveName:
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origDL := upgradeDownloadBase
	upgradeDownloadBase = srv.URL
	t.Cleanup(func() { upgradeDownloadBase = origDL })

	dir := t.TempDir()
	origBin := filepath.Join(dir, "mem")
	if err := os.WriteFile(origBin, []byte("original-mem"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runMain(t, "", "upgrade", "--version", "v9.9.9", "--dir", dir)
	if code != ExitError || !strings.Contains(stderr, "SHA-256") {
		t.Fatalf("checksum mismatch should fail with SHA-256 error: code=%d stderr=%q", code, stderr)
	}
	got, _ := os.ReadFile(origBin)
	if string(got) != "original-mem" {
		t.Fatalf("existing binary was overwritten on checksum mismatch: %q", got)
	}
}

func TestUpgradeTokenScopedAndPathTraversalRejected(t *testing.T) {
	// Token must NOT be sent to non-api.github.com hosts.
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"tag_name": "v9.9.9"}`))
	}))
	defer srv.Close()

	origAPI := upgradeAPIBase
	upgradeAPIBase = srv.URL
	t.Cleanup(func() { upgradeAPIBase = origAPI })
	t.Setenv("GITHUB_TOKEN", "secret-token-must-not-leak")

	code, _, stderr := runMain(t, "", "upgrade", "--check")
	if code != ExitOK {
		t.Fatalf("upgrade --check exit=%d stderr=%q", code, stderr)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization header leaked to non-api.github.com host: %q", gotAuth)
	}

	// Path traversal & non-binary names must be rejected.
	for _, bad := range []string{"../mem", "/usr/local/bin/mem", "../../etc/passwd", "README.md"} {
		if _, ok := allowedUpgradeBinary(bad); ok {
			t.Errorf("allowedUpgradeBinary(%q) = true, want false", bad)
		}
	}
}
