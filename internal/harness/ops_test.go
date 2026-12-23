package harness

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestScheduleDryRunAndApplyAllOS(t *testing.T) {
	for _, tc := range []struct {
		osName   string
		wantFile string
		wantCmd  string
	}{
		{"darwin", "Library/LaunchAgents/" + launchdLabel + ".plist", "launchctl load -w"},
		{"linux", ".config/systemd/user/" + systemdTimerName, "systemctl --user enable --now"},
		{"windows", "my-memory/.memory/run-maintain.ps1", "schtasks /Create"},
	} {
		t.Run(tc.osName, func(t *testing.T) {
			f := newFixture(t)
			opts := f.opts()
			opts.OS = tc.osName

			var out, errb bytes.Buffer
			code := RunWithOptions(opts, nil, &out, &errb)
			if code != ExitOK {
				t.Fatalf("dry-run exit = %d stderr=%q", code, errb.String())
			}
			if _, err := os.Stat(filepath.Join(f.home, filepath.FromSlash(tc.wantFile))); err == nil {
				t.Fatalf("dry-run must not write %s", tc.wantFile)
			}

			out.Reset()
			errb.Reset()
			code = RunWithOptions(opts, []string{"--schedule", "--yes"}, &out, &errb)
			if code != ExitOK {
				t.Fatalf("apply exit = %d stderr=%q\nout=%s", code, errb.String(), out.String())
			}
			data, err := os.ReadFile(filepath.Join(f.home, filepath.FromSlash(tc.wantFile)))
			if err != nil || len(data) == 0 {
				t.Fatalf("expected %s to be written: %v", tc.wantFile, err)
			}
			if !strings.Contains(strings.Join(f.rec.calls, "\n"), tc.wantCmd) {
				t.Fatalf("expected command %q in %v", tc.wantCmd, f.rec.calls)
			}

			// Idempotent rerun skips rewriting identical files.
			out.Reset()
			code = RunWithOptions(opts, []string{"--schedule", "--yes"}, &out, &errb)
			if code != ExitOK || !strings.Contains(out.String(), "มีอยู่แล้ว ข้าม") {
				t.Fatalf("idempotent rerun unexpected (%d): %s", code, out.String())
			}
		})
	}
}

func TestGitHooksInstallBackupAndProbe(t *testing.T) {
	f := newFixture(t)
	memHome := filepath.Join(f.home, "my-memory")
	if err := os.MkdirAll(filepath.Join(memHome, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	// --git-hooks without --yes must fail with ExitUsage.
	code, _, _ := f.run(t, "--git-hooks")
	if code != ExitUsage {
		t.Fatalf("--git-hooks without --yes exit = %d, want ExitUsage", code)
	}

	// Pre-existing pre-commit must be backed up.
	preCommitPath := filepath.Join(memHome, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(preCommitPath, []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Stub mem binary to record its argv when pre-commit runs.
	argsLog := filepath.Join(f.home, "mem-args.txt")
	stub := "#!/bin/sh\nprintf '%s\\n' \"$*\" > " + shQuote(argsLog) + "\n"
	if err := os.WriteFile(f.memBin, []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := f.run(t, "--git-hooks", "--yes")
	if code != ExitOK {
		t.Fatalf("--git-hooks --yes failed (%d): %s\n%s", code, errOut, out)
	}
	if baks := f.backups(t); len(baks) != 1 {
		t.Fatalf("expected 1 backup of pre-commit, got %v", baks)
	}

	// Execute installed pre-commit and verify it calls `mem --home <memHome> verify`.
	cmd := exec.Command(preCommitPath)
	if runtime.GOOS == "windows" {
		// Windows cannot exec an extensionless script; git runs hooks through sh.
		cmd = exec.Command("sh", preCommitPath)
	}
	if cerr := cmd.Run(); cerr != nil {
		t.Fatalf("pre-commit execution failed: %v", cerr)
	}
	gotArgs, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	wantArgs := "--home " + memHome + " verify"
	if strings.TrimSpace(string(gotArgs)) != wantArgs {
		t.Fatalf("pre-commit invoked %q, want %q", strings.TrimSpace(string(gotArgs)), wantArgs)
	}
}
