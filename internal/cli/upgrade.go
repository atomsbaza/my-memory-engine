package cli

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/version"
)

const (
	defaultUpgradeRepo        = "atomsbaza/my-memory-engine"
	defaultGitHubAPIBase      = "https://api.github.com"
	defaultGitHubDownloadBase = "https://github.com"
	maxUpgradeDownloadBytes   = 128 << 20 // 128 MiB cap for archive/binary extraction
	maxChecksumsBytes         = 1 << 20   // 1 MiB cap for checksums.txt
)

var (
	upgradeAPIBase      = defaultGitHubAPIBase
	upgradeDownloadBase = defaultGitHubDownloadBase
	upgradeHTTPClient   = &http.Client{Timeout: 60 * time.Second}
	upgradeGOOS         = runtime.GOOS
	upgradeGOARCH       = runtime.GOARCH
)

func cmdUpgrade(e *Env, c command, argv []string) int {
	fs := e.flagSet(c)
	checkOnly := fs.Bool("check", false, "ตรวจเวอร์ชันล่าสุดอย่างเดียวโดยไม่ดาวน์โหลดหรือเขียนไฟล์")
	targetVer := fs.String("version", "", "ระบุ tag เวอร์ชันที่ต้องการ (เช่น v0.6.0)")
	installDir := fs.String("dir", "", "โฟลเดอร์ปลายทาง (default: โฟลเดอร์ของ executable ปัจจุบัน)")
	if _, code, stop := e.parseArgs(c, fs, argv); stop {
		return code
	}

	tag := normalizeTag(*targetVer)
	if tag == "" {
		var err error
		tag, err = fetchLatestTag()
		if err != nil {
			return e.fail(err)
		}
	}

	currentTag := normalizeTag(version.Version)
	if *checkOnly {
		fmt.Fprintf(e.Stdout, "current: %s\nlatest:  %s\n", currentTag, tag)
		if tag == currentTag {
			fmt.Fprintln(e.Stdout, "status:  up to date")
		} else {
			fmt.Fprintln(e.Stdout, "status:  update available")
		}
		return ExitOK
	}

	if tag == currentTag && *targetVer == "" {
		fmt.Fprintf(e.Stdout, "mem %s เป็นเวอร์ชันล่าสุดแล้ว\n", currentTag)
		return ExitOK
	}

	dir := strings.TrimSpace(*installDir)
	if dir == "" {
		exe, err := os.Executable()
		if err != nil {
			return e.fail(fmt.Errorf("upgrade: หาตำแหน่ง executable ไม่ได้: %w", err))
		}
		dir = filepath.Dir(exe)
	}

	verNum := strings.TrimPrefix(tag, "v")
	ext := "tar.gz"
	if upgradeGOOS == "windows" {
		ext = "zip"
	}
	archiveName := fmt.Sprintf("mem_%s_%s_%s.%s", verNum, upgradeGOOS, upgradeGOARCH, ext)

	tmpDir, err := os.MkdirTemp("", "mem-upgrade-")
	if err != nil {
		return e.fail(fmt.Errorf("upgrade: mktemp: %w", err))
	}
	defer os.RemoveAll(tmpDir)

	baseDL := strings.TrimRight(upgradeDownloadBase, "/") + "/" + defaultUpgradeRepo + "/releases/download/" + tag
	checksumData, err := downloadBytes(baseDL+"/checksums.txt", maxChecksumsBytes)
	if err != nil {
		return e.fail(fmt.Errorf("upgrade: ดาวน์โหลด checksums.txt: %w", err))
	}
	wantSHA, ok := parseChecksum(string(checksumData), archiveName)
	if !ok {
		return e.fail(fmt.Errorf("upgrade: ไม่พบ checksum ของ %s ใน checksums.txt", archiveName))
	}

	archivePath := filepath.Join(tmpDir, archiveName)
	if err := downloadFile(baseDL+"/"+archiveName, archivePath, maxUpgradeDownloadBytes); err != nil {
		return e.fail(fmt.Errorf("upgrade: ดาวน์โหลด %s: %w", archiveName, err))
	}

	gotSHA, err := fileSHA256(archivePath)
	if err != nil {
		return e.fail(err)
	}
	if !strings.EqualFold(gotSHA, wantSHA) {
		return e.fail(fmt.Errorf("upgrade: SHA-256 ไม่ตรงกันสำหรับ %s (got %s, want %s)", archiveName, gotSHA, wantSHA))
	}

	installed, err := extractAndInstallBinaries(archivePath, dir, ext == "zip")
	if err != nil {
		return e.fail(err)
	}
	fmt.Fprintf(e.Stdout, "upgraded %s -> %s (%s)\n", strings.Join(installed, ", "), tag, dir)
	return ExitOK
}

func normalizeTag(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "v") {
		return "v" + v
	}
	return v
}

func fetchLatestTag() (string, error) {
	urlStr := strings.TrimRight(upgradeAPIBase, "/") + "/repos/" + defaultUpgradeRepo + "/releases/latest"
	req, err := http.NewRequest(http.MethodGet, urlStr, nil)
	if err != nil {
		return "", fmt.Errorf("upgrade: build request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if u, uerr := url.Parse(urlStr); uerr == nil && strings.EqualFold(u.Scheme, "https") && strings.EqualFold(u.Hostname(), "api.github.com") {
		if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		} else if tok := strings.TrimSpace(os.Getenv("GH_TOKEN")); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}

	resp, err := upgradeHTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("upgrade: ตรวจ release ล่าสุดไม่สำเร็จ: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("upgrade: GitHub API HTTP %d", resp.StatusCode)
	}
	var doc struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return "", fmt.Errorf("upgrade: parse release JSON: %w", err)
	}
	tag := normalizeTag(doc.TagName)
	if tag == "" {
		return "", fmt.Errorf("upgrade: GitHub release ไม่มี tag_name")
	}
	return tag, nil
}

func downloadBytes(rawURL string, maxBytes int64) ([]byte, error) {
	resp, err := upgradeHTTPClient.Get(rawURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d (%s)", resp.StatusCode, rawURL)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("ไฟล์ใหญ่เกินขีดจำกัด (%d bytes)", maxBytes)
	}
	return data, nil
}

func downloadFile(rawURL, dest string, maxBytes int64) error {
	resp, err := upgradeHTTPClient.Get(rawURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d (%s)", resp.StatusCode, rawURL)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return err
	}
	if n > maxBytes {
		return fmt.Errorf("ไฟล์ใหญ่เกินขีดจำกัด (%d bytes)", maxBytes)
	}
	return f.Close()
}

func parseChecksum(body, filename string) (string, bool) {
	for _, line := range strings.Split(body, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == filename {
			return fields[0], true
		}
	}
	return "", false
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func allowedUpgradeBinary(name string) (string, bool) {
	if strings.Contains(name, "..") || filepath.IsAbs(name) {
		return "", false
	}
	base := filepath.Base(filepath.ToSlash(name))
	if upgradeGOOS == "windows" {
		if base == "mem.exe" || base == "mem-install.exe" {
			return base, true
		}
		return "", false
	}
	if base == "mem" || base == "mem-install" {
		return base, true
	}
	return "", false
}

func extractAndInstallBinaries(archivePath, installDir string, isZip bool) ([]string, error) {
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		return nil, fmt.Errorf("upgrade: mkdir %s: %w", installDir, err)
	}
	var installed []string
	if isZip {
		zr, err := zip.OpenReader(archivePath)
		if err != nil {
			return nil, fmt.Errorf("upgrade: open zip: %w", err)
		}
		defer zr.Close()
		for _, f := range zr.File {
			if f.FileInfo().IsDir() {
				continue
			}
			binName, ok := allowedUpgradeBinary(f.Name)
			if !ok {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return nil, fmt.Errorf("upgrade: read zip entry %s: %w", f.Name, err)
			}
			err = atomicInstallReader(filepath.Join(installDir, binName), io.LimitReader(rc, maxUpgradeDownloadBytes))
			_ = rc.Close()
			if err != nil {
				return nil, err
			}
			installed = append(installed, binName)
		}
	} else {
		f, err := os.Open(archivePath)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		gr, err := gzip.NewReader(f)
		if err != nil {
			return nil, fmt.Errorf("upgrade: gzip: %w", err)
		}
		defer gr.Close()
		tr := tar.NewReader(gr)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("upgrade: tar: %w", err)
			}
			if hdr.Typeflag != tar.TypeReg {
				continue
			}
			binName, ok := allowedUpgradeBinary(hdr.Name)
			if !ok {
				continue
			}
			if err := atomicInstallReader(filepath.Join(installDir, binName), io.LimitReader(tr, maxUpgradeDownloadBytes)); err != nil {
				return nil, err
			}
			installed = append(installed, binName)
		}
	}
	if len(installed) == 0 {
		return nil, fmt.Errorf("upgrade: ไม่พบ binary mem ใน archive")
	}
	return installed, nil
}

func atomicInstallReader(dest string, r io.Reader) error {
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".mem-upgrade-*")
	if err != nil {
		return fmt.Errorf("upgrade: create temp in %s: %w", filepath.Dir(dest), err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	n, err := io.Copy(tmp, io.LimitReader(r, maxUpgradeDownloadBytes+1))
	if err != nil {
		_ = tmp.Close()
		return fmt.Errorf("upgrade: write %s: %w", dest, err)
	}
	if n > maxUpgradeDownloadBytes {
		_ = tmp.Close()
		return fmt.Errorf("upgrade: %s ใหญ่เกินขีดจำกัด (%d bytes)", dest, maxUpgradeDownloadBytes)
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("upgrade: chmod %s: %w", dest, err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		if runtime.GOOS == "windows" {
			oldPath := dest + ".old"
			_ = os.Remove(oldPath)
			if rerr := os.Rename(dest, oldPath); rerr == nil {
				if rerr2 := os.Rename(tmpPath, dest); rerr2 == nil {
					cleanup = false
					return nil
				}
			}
		}
		return fmt.Errorf("upgrade: install %s: %w", dest, err)
	}
	cleanup = false
	return nil
}
