package cli_test

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInstallerScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is for macOS/Linux/WSL2")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(repoRoot, "install.sh")

	// 1. POSIX shell syntax check.
	if out, err := exec.Command("sh", "-n", script).CombinedOutput(); err != nil {
		t.Fatalf("sh -n install.sh failed: %v\n%s", err, out)
	}

	// 2. Build a local mock release archive + checksums.txt for the current OS/arch.
	distDir := t.TempDir()
	archiveName := fmt.Sprintf("mem_0.5.0_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	archivePath := filepath.Join(distDir, archiveName)

	createArchive := func(memBody string) []byte {
		f, err := os.Create(archivePath)
		if err != nil {
			t.Fatal(err)
		}
		gw := gzip.NewWriter(f)
		tw := tar.NewWriter(gw)
		for _, item := range []struct {
			name, body string
		}{
			{"mem", memBody},
			{"mem-install", "#!/bin/sh\necho mem-install-ok\n"},
		} {
			hdr := &tar.Header{
				Name: item.name,
				Mode: 0o755,
				Size: int64(len(item.body)),
			}
			if err := tw.WriteHeader(hdr); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write([]byte(item.body)); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(archivePath)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	raw := createArchive("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"mem 0.5.0\"; fi\n")
	sum := sha256.Sum256(raw)
	sumsTxt := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), archiveName)
	if err := os.WriteFile(filepath.Join(distDir, "checksums.txt"), []byte(sumsTxt), 0o644); err != nil {
		t.Fatal(err)
	}

	installDir := filepath.Join(t.TempDir(), "bin")

	// 3. Install from local dir and verify binaries + --version output.
	out, err := exec.Command("sh", script, "--from-dir", distDir, "--dir", installDir, "--version", "v0.5.0").CombinedOutput()
	if err != nil {
		t.Fatalf("install.sh failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "mem 0.5.0") {
		t.Fatalf("expected mem 0.5.0 in output, got:\n%s", out)
	}
	for _, bin := range []string{"mem", "mem-install"} {
		info, serr := os.Stat(filepath.Join(installDir, bin))
		if serr != nil || info.Mode()&0o111 == 0 {
			t.Fatalf("expected executable %s, err=%v", bin, serr)
		}
	}

	// 4. Tampered archive must fail loudly on checksum verification.
	_ = createArchive("#!/bin/sh\necho tampered\n")
	badDir := filepath.Join(t.TempDir(), "bad")
	if out, err := exec.Command("sh", script, "--from-dir", distDir, "--dir", badDir, "--version", "v0.5.0").CombinedOutput(); err == nil {
		t.Fatalf("expected checksum mismatch failure, got success:\n%s", out)
	}

	// 5. Uninstall removes both binaries.
	if out, err := exec.Command("sh", script, "--dir", installDir, "--uninstall").CombinedOutput(); err != nil {
		t.Fatalf("uninstall failed: %v\n%s", err, out)
	}
	for _, bin := range []string{"mem", "mem-install"} {
		if _, err := os.Stat(filepath.Join(installDir, bin)); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed", bin)
		}
	}
}
