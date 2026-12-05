// `mem links` — the read-only link explorer: how one record connects to the
// rest of the corpus (outbound/inbound supersede chains, evidence ids, body
// [id: …] markers, --related by scope/tags, and with --mentions the bare id
// mentions inside bodies). It never writes: no touch, no log event, no git.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
)

// cmdLinks implements `mem links <id|prefix> [--depth N] [--related] [--mentions] [--json]`.
func cmdLinks(e *Env, c command, argv []string) int {
	fs := e.flagSet(c)
	depth := fs.Int("depth", 1, "ขยาย supersede chain แบบทอดทอง (1-10)")
	related := fs.Bool("related", false, "แสดง same-scope และ shared-tags")
	mentions := fs.Bool("mentions", false, "รวม id mention เปล่า (bare) ใน body เป็น edge ชนิด mention")
	asJSON := fs.Bool("json", false, "พิมพ์เป็น JSON document เดียว")
	args, code, stop := e.parseArgs(c, fs, argv)
	if stop {
		return code
	}
	if code, stop := e.needArgs(len(args), 1, "<id>"); stop {
		return code
	}
	if *depth < 1 || *depth > domain.MaxLinksDepth {
		return e.usagef("--depth ต้องอยู่ระหว่าง 1 ถึง %d", domain.MaxLinksDepth)
	}

	root, err := e.root()
	if err != nil {
		return e.fail(err)
	}
	recs, err := e.scan(root)
	if err != nil {
		return e.fail(err)
	}

	payload, err := domain.BuildLinks(recs, args[0], domain.LinksOptions{
		Depth:    *depth,
		Related:  *related,
		Mentions: *mentions,
	})
	if err != nil {
		var amb *domain.LinksAmbiguousError
		if errors.As(err, &amb) {
			fmt.Fprintln(e.Stderr, "candidates:")
			for _, m := range amb.Candidates {
				fmt.Fprintf(e.Stderr, "  %s  [%s/%s] %s\n", m.ID, m.Layer, m.Scope, m.Title)
			}
			return ExitGuard
		}
		if errors.Is(err, domain.ErrLinksNotFound) {
			fmt.Fprintf(e.Stderr, "mem: ไม่พบ record: %s\n", args[0])
			return ExitError
		}
		return e.fail(err)
	}

	if *asJSON {
		enc := json.NewEncoder(e.Stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(payload); err != nil {
			return e.fail(err)
		}
		return ExitOK
	}

	fmt.Fprint(e.Stdout, domain.FormatLinksText(payload, recs))
	return ExitOK
}
