package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
)

func cmdExport(e *Env, c command, argv []string) int {
	fs := e.flagSet(c)
	format := fs.String("format", "jsonl", "รูปแบบเอาต์พุต: jsonl | bundle | md")
	dest := fs.String("o", "", "ไฟล์ปลายทาง (default: stdout สำหรับ jsonl/md; ต้องระบุสำหรับ bundle)")
	scope := fs.String("scope", "", "กรอง scope")
	var layers stringsFlag
	fs.Var(&layers, "layer", "กรอง layer (ซ้ำได้)")
	all := fs.Bool("all", false, "รวม superseded/archived ด้วย")
	includePrivate := fs.Bool("include-private", false, "รวม sensitivity=private (ยังคงข้าม quarantine)")
	args, code, stop := e.parseArgs(c, fs, argv)
	if stop {
		return code
	}
	if len(args) != 0 {
		return e.usagef("export ไม่รับ positional argument: %s", args[0])
	}

	fmtNorm := strings.ToLower(strings.TrimSpace(*format))
	if fmtNorm != "jsonl" && fmtNorm != "bundle" && fmtNorm != "md" {
		return e.usagef("--format ต้องเป็น jsonl, bundle หรือ md (ได้: %s)", *format)
	}
	if fmtNorm == "bundle" && *dest == "" {
		return e.usagef("--format bundle ต้องระบุไฟล์ปลายทางด้วย -o <file.tar.gz>")
	}

	root, err := e.root()
	if err != nil {
		return e.fail(err)
	}
	opts := domain.ExportOptions{
		Format:          fmtNorm,
		Scope:           *scope,
		Layers:          layers,
		IncludeInactive: *all,
		IncludePrivate:  *includePrivate,
	}

	if *dest == "" || *dest == "-" {
		res, eerr := domain.Export(root, opts, e.Stdout)
		if eerr != nil {
			return e.fail(eerr)
		}
		fmt.Fprintf(e.Stderr, "exported %d records (%s · skipped_private=%d · skipped_inactive=%d)\n",
			res.Count, res.Format, res.SkippedPrivate, res.SkippedInactive)
		return ExitOK
	}

	if derr := os.MkdirAll(filepath.Dir(*dest), 0o755); derr != nil {
		return e.fail(derr)
	}
	tmp := *dest + ".tmp"
	f, ferr := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if ferr != nil {
		return e.fail(ferr)
	}
	res, eerr := domain.Export(root, opts, f)
	cerr := f.Close()
	if eerr != nil {
		_ = os.Remove(tmp)
		return e.fail(eerr)
	}
	if cerr != nil {
		_ = os.Remove(tmp)
		return e.fail(cerr)
	}
	if rerr := os.Rename(tmp, *dest); rerr != nil {
		_ = os.Remove(tmp)
		return e.fail(rerr)
	}
	fmt.Fprintf(e.Stdout, "exported %d records to %s (%s · skipped_private=%d · skipped_inactive=%d)\n",
		res.Count, *dest, res.Format, res.SkippedPrivate, res.SkippedInactive)
	return ExitOK
}
