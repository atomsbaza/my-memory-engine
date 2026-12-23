package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/atomsbaza/my-memory-engine/internal/priv"
)

func TestCLIKeyInitAndStatus(t *testing.T) {
	home := fixtureHome(t)
	keyPath := filepath.Join(home, ".memory", "age.key")

	code, out, stderr := runHome(t, home, "", "key", "init")
	mustCode(t, ExitOK, code, out, stderr, "key init")
	if !strings.Contains(out, "recipient: age1") {
		t.Fatalf("key init missing public recipient:\n%s", out)
	}
	if strings.Contains(out, "AGE-SECRET-KEY-") || strings.Contains(stderr, "AGE-SECRET-KEY-") {
		t.Fatalf("key init leaked secret key to output!")
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat key file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %o, want 0600", info.Mode().Perm())
	}

	// Second init without --out must refuse to overwrite existing key file.
	code, _, stderr = runHome(t, home, "", "key", "init")
	if code == ExitOK {
		t.Fatalf("second key init should fail instead of overwriting, stderr=%q", stderr)
	}

	code, out, stderr = runHome(t, home, "", "key", "status", "--json")
	mustCode(t, ExitOK, code, out, stderr, "key status --json")
	var rep keyStatusReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("key status json: %v\n%s", err, out)
	}
	if !rep.DefaultKeyExists {
		t.Fatalf("expected DefaultKeyExists=true, got %+v", rep)
	}
}

func TestDoctorPrivateDecryptProbe(t *testing.T) {
	home := fixtureHome(t)
	recip, sec, err := priv.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(t.TempDir(), "age.key")
	if err := priv.WriteKeyFile(keyFile, sec); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEM_AGE_RECIPIENT", recip)
	t.Setenv("MEM_AGE_KEY_FILE", keyFile)

	note := filepath.Join(t.TempDir(), "priv.md")
	if err := os.WriteFile(note, []byte("**Rule.** Secret note.\n**NOT.** leak.\n**Evidence.** test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := runHome(t, home, "", "add", "--no-commit", "--layer", "lesson", "--scope", "global", "--sensitivity", "private", "--file", note)
	mustCode(t, ExitOK, code, out, stderr, "add private")

	code, out, stderr = runHome(t, home, "", "reindex")
	mustCode(t, ExitOK, code, out, stderr, "reindex")

	// Valid key: doctor passes and reports 1/1 encrypted decrypt ok.
	code, out, stderr = runHome(t, home, "", "doctor")
	mustCode(t, ExitOK, code, out, stderr, "doctor with valid key")
	if !strings.Contains(out, "1/1 encrypted decrypt ok") {
		t.Fatalf("doctor output missing decrypt ok:\n%s", out)
	}

	// Wrong key: doctor must fail loudly.
	_, wrongSec, err := priv.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	wrongFile := filepath.Join(t.TempDir(), "wrong.key")
	if err := priv.WriteKeyFile(wrongFile, wrongSec); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEM_AGE_KEY_FILE", wrongFile)
	code, out, _ = runHome(t, home, "", "doctor")
	if code != ExitError || !strings.Contains(out, "private") || !strings.Contains(out, "FAIL") {
		t.Fatalf("doctor with wrong key: code=%d out=%s", code, out)
	}
}
