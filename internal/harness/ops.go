package harness

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	launchdLabel       = "io.github.atomsbaza.my-memory.maintain"
	systemdServiceName = "my-memory-maintain.service"
	systemdTimerName   = "my-memory-maintain.timer"
	windowsTaskName    = "MyMemoryMaintain"
)

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func (i *Installer) writeManagedFile(path string, content []byte, perm os.FileMode, dry bool, label string) (changed bool, ok bool) {
	existing, err := os.ReadFile(path)
	if err == nil && bytes.Equal(existing, content) {
		i.say("  %s: มีอยู่แล้ว ข้าม (%s)", label, path)
		return false, true
	}
	if dry {
		i.say("  [dry-run] เขียน %s (%s)", path, label)
		return true, true
	}
	if err == nil {
		backup := path + ".bak-" + i.opt.Now().Format(backupTimeFormat)
		if berr := copyFile(path, backup); berr != nil {
			i.fail(fmt.Errorf("%s: backup %s: %w", label, path, berr))
			return false, false
		}
	}
	if merr := os.MkdirAll(filepath.Dir(path), 0o755); merr != nil {
		i.fail(fmt.Errorf("%s: mkdir %s: %w", label, path, merr))
		return false, false
	}
	if werr := os.WriteFile(path, content, perm); werr != nil {
		i.fail(fmt.Errorf("%s: write %s: %w", label, path, werr))
		return false, false
	}
	i.say("  %s: เขียน %s", label, path)
	return true, true
}

// ---------------------------------------------------------------------------
// Schedule section (--schedule)
// ---------------------------------------------------------------------------

func (i *Installer) scheduleSection(dry bool) {
	i.say("")
	i.say("== Schedule (maintain + bundle backup) ==")
	if i.opt.MemHome == "" {
		i.say("  schedule: ข้าม — ไม่ทราบ --mem-home")
		return
	}

	switch i.opt.OS {
	case "darwin":
		runner := filepath.Join(i.opt.MemHome, ".memory", "run-maintain.sh")
		_, ok1 := i.writeManagedFile(runner, []byte(i.unixRunnerScript()), 0o755, dry, "runner")
		plist := relToHome(i.opt.Home, "Library/LaunchAgents/"+launchdLabel+".plist")
		logPath := filepath.Join(i.opt.MemHome, ".memory", "maintain.log")
		_, ok2 := i.writeManagedFile(plist, []byte(darwinPlist(runner, logPath)), 0o644, dry, "launchd")
		if dry {
			i.say("  [dry-run] launchctl load -w %s", plist)
			return
		}
		if !ok1 || !ok2 {
			return
		}
		_, _ = i.opt.Run("launchctl", "unload", plist)
		if _, err := i.opt.Run("launchctl", "load", "-w", plist); err != nil {
			i.fail(fmt.Errorf("schedule: launchctl load: %w", err))
		}
	case "linux":
		runner := filepath.Join(i.opt.MemHome, ".memory", "run-maintain.sh")
		_, ok1 := i.writeManagedFile(runner, []byte(i.unixRunnerScript()), 0o755, dry, "runner")
		svc := relToHome(i.opt.Home, ".config/systemd/user/"+systemdServiceName)
		tmr := relToHome(i.opt.Home, ".config/systemd/user/"+systemdTimerName)
		_, ok2 := i.writeManagedFile(svc, []byte(linuxServiceUnit(runner)), 0o644, dry, "systemd-service")
		_, ok3 := i.writeManagedFile(tmr, []byte(linuxTimerUnit()), 0o644, dry, "systemd-timer")
		if dry {
			i.say("  [dry-run] systemctl --user daemon-reload && systemctl --user enable --now %s", systemdTimerName)
			return
		}
		if !ok1 || !ok2 || !ok3 {
			return
		}
		if _, err := i.opt.Run("systemctl", "--user", "daemon-reload"); err != nil {
			i.fail(fmt.Errorf("schedule: systemctl daemon-reload: %w", err))
		}
		if _, err := i.opt.Run("systemctl", "--user", "enable", "--now", systemdTimerName); err != nil {
			i.fail(fmt.Errorf("schedule: systemctl enable: %w", err))
		}
	case "windows":
		runner := filepath.Join(i.opt.MemHome, ".memory", "run-maintain.ps1")
		_, ok1 := i.writeManagedFile(runner, []byte(i.windowsRunnerScript()), 0o644, dry, "runner")
		cmdArg := fmt.Sprintf(`powershell -NoProfile -ExecutionPolicy Bypass -File "%s"`, runner)
		if dry {
			i.say(`  [dry-run] schtasks /Create /F /SC DAILY /ST 03:15 /TN %s /TR %s`, windowsTaskName, cmdArg)
			return
		}
		if !ok1 {
			return
		}
		if _, err := i.opt.Run("schtasks", "/Create", "/F", "/SC", "DAILY", "/ST", "03:15", "/TN", windowsTaskName, "/TR", cmdArg); err != nil {
			i.fail(fmt.Errorf("schedule: schtasks: %w", err))
		}
	default:
		i.say("  schedule: ไม่รองรับ OS %q — ข้าม", i.opt.OS)
	}
}

func (i *Installer) unixRunnerScript() string {
	return fmt.Sprintf(`#!/usr/bin/env sh
# managed by mem-install --schedule
set -eu
mkdir -p %s
%s --home %s maintain
%s --home %s export --format bundle -o %s/backup-"$(date +%%Y-%%m-%%d)".tar.gz
`,
		shQuote(i.opt.BackupDir),
		shQuote(i.opt.MemBin), shQuote(i.opt.MemHome),
		shQuote(i.opt.MemBin), shQuote(i.opt.MemHome), shQuote(i.opt.BackupDir),
	)
}

func (i *Installer) windowsRunnerScript() string {
	return fmt.Sprintf(`# managed by mem-install --schedule
$ErrorActionPreference = 'Stop'
$backupDir = %s
New-Item -ItemType Directory -Force -Path $backupDir | Out-Null
& %s --home %s maintain
$stamp = Get-Date -Format 'yyyy-MM-dd'
& %s --home %s export --format bundle -o (Join-Path $backupDir ("backup-" + $stamp + ".tar.gz"))
`,
		psQuote(i.opt.BackupDir),
		psQuote(i.opt.MemBin), psQuote(i.opt.MemHome),
		psQuote(i.opt.MemBin), psQuote(i.opt.MemHome),
	)
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

func darwinPlist(runner, logPath string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>/bin/sh</string>
    <string>%s</string>
  </array>
  <key>StartCalendarInterval</key>
  <dict>
    <key>Hour</key>
    <integer>3</integer>
    <key>Minute</key>
    <integer>15</integer>
  </dict>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, launchdLabel, xmlEscape(runner), xmlEscape(logPath), xmlEscape(logPath))
}

func linuxServiceUnit(runner string) string {
	return fmt.Sprintf(`[Unit]
Description=my-memory maintenance and bundle backup

[Service]
Type=oneshot
ExecStart=/bin/sh %s
`, shQuote(runner))
}

func linuxTimerUnit() string {
	return `[Unit]
Description=Daily my-memory maintenance and bundle backup

[Timer]
OnCalendar=daily
Persistent=true

[Install]
WantedBy=timers.target
`
}

// ---------------------------------------------------------------------------
// Git hooks section (--git-hooks)
// ---------------------------------------------------------------------------

func (i *Installer) gitHooksSection(dry bool) {
	i.say("")
	i.say("== Git hooks (memory data repo) ==")
	if i.opt.MemHome == "" {
		i.say("  git-hooks: ข้าม — ไม่ทราบ --mem-home")
		return
	}
	gitDir := filepath.Join(i.opt.MemHome, ".git")
	if _, err := os.Stat(gitDir); err != nil {
		if dry {
			i.say("  git-hooks: ไม่พบ %s — ข้าม", gitDir)
			return
		}
		i.fail(fmt.Errorf("git-hooks: ไม่พบ git repo ที่ %s", i.opt.MemHome))
		return
	}
	hooksDir := filepath.Join(gitDir, "hooks")
	preCommit := fmt.Sprintf(`#!/usr/bin/env sh
# managed by mem-install --git-hooks
set -eu
%s --home %s verify
`, shQuote(i.opt.MemBin), shQuote(i.opt.MemHome))

	prePush := fmt.Sprintf(`#!/usr/bin/env sh
# managed by mem-install --git-hooks
set -eu
%s --home %s verify
if command -v gitleaks >/dev/null 2>&1; then
  gitleaks git %s --no-banner --redact
fi
`, shQuote(i.opt.MemBin), shQuote(i.opt.MemHome), shQuote(i.opt.MemHome))

	i.writeManagedFile(filepath.Join(hooksDir, "pre-commit"), []byte(preCommit), 0o755, dry, "pre-commit")
	i.writeManagedFile(filepath.Join(hooksDir, "pre-push"), []byte(prePush), 0o755, dry, "pre-push")
}
