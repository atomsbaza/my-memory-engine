// `mem ui` — the local inspector and curator. The server lives in internal/ui;
// this file parses the flags, injects the hook's selection, opens the browser
// and owns the process lifetime.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/embed"
	"github.com/atomsbaza/my-memory-engine/internal/ui"
	"github.com/atomsbaza/my-memory-engine/internal/version"
)

// Seams the tests replace: how long the server runs, how a browser is opened
// and who hears that the server is up.
var (
	uiContext = func() (context.Context, context.CancelFunc) {
		return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	}
	uiOpenBrowser = openBrowser
	uiReady       = func(link string) {}
)

const uiShutdownWait = 5 * time.Second

func cmdUI(e *Env, c command, argv []string) int {
	fs := e.flagSet(c)
	port := fs.Int("port", 0, "port บน 127.0.0.1 (0 = สุ่ม)")
	noOpen := fs.Bool("no-open", false, "ไม่ต้องเปิด browser")
	name := fs.String("name", "", "ชื่อที่แสดงของ memory home (default: ชื่อ directory)")
	args, code, stop := e.parseArgs(c, fs, argv)
	if stop {
		return code
	}
	if len(args) > 0 {
		return e.usagef("ui ไม่รับ argument: %s", args[0])
	}
	if *port < 0 || *port > 65535 {
		return e.usagef("--port ต้องอยู่ในช่วง 0-65535")
	}
	root, err := e.root()
	if err != nil {
		return e.fail(err)
	}
	if info, serr := os.Stat(root); serr != nil || !info.IsDir() {
		return e.fail(fmt.Errorf("ไม่พบ memory home: %s", root))
	}
	label := *name
	if label == "" {
		label = filepath.Base(root)
	}

	// Listen for signals before the link is out, so Ctrl-C is never abrupt.
	ctx, cancel := uiContext()
	defer cancel()
	server, err := ui.Listen(ui.Options{
		Root:    root,
		Name:    label,
		Version: version.Version,
		Recall:  e.inspectRecall(root),
		Log:     e.Stderr,
	}, *port)
	if err != nil {
		return e.fail(err)
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve() }()

	link, err := server.NewLink()
	if err == nil {
		fmt.Fprintln(e.Stdout, link)
		fmt.Fprintln(e.Stderr, "mem: ลิงก์ใช้ได้ครั้งเดียวภายใน 60 วินาที — กด Enter เพื่อรับลิงก์ใหม่ · Ctrl-C เพื่อหยุด")
		if !*noOpen {
			// The launcher may stay alive as long as the browser does.
			open := uiOpenBrowser
			go func() {
				if oerr := open(link); oerr != nil {
					fmt.Fprintf(e.Stderr, "mem: เปิด browser ไม่ได้ (%v) — เปิด URL ด้านบนเอง\n", oerr)
				}
			}()
		}
		uiReady(link)
		ignoreTTYInput()
		go e.printLinkOnEnter(server)
		select {
		case <-ctx.Done():
		case serveErr := <-served: // the listener failed; reported below
			served <- serveErr
		}
	}
	cancel() // a second Ctrl-C now kills the process

	stopCtx, done := context.WithTimeout(context.Background(), uiShutdownWait)
	defer done()
	serr := server.Shutdown(stopCtx)
	if err = errors.Join(err, <-served, serr); err != nil {
		return e.fail(err)
	}
	return ExitOK
}

// printLinkOnEnter issues a new link for every line typed, so an expired code
// does not require a restart. It ends with stdin.
func (e *Env) printLinkOnEnter(server *ui.Server) {
	if e.Stdin == nil {
		return
	}
	lines := bufio.NewScanner(e.Stdin)
	for lines.Scan() {
		link, err := server.NewLink()
		if err != nil {
			fmt.Fprintf(e.Stderr, "mem: สร้างลิงก์ใหม่ไม่ได้: %v\n", err)
			continue
		}
		fmt.Fprintln(e.Stdout, link)
	}
}

// inspectRecall adapts the hook's selection for the Recall Inspector. It logs
// nothing (the inspector writes nothing) and uses embeddings only when they
// stay on this machine.
func (e *Env) inspectRecall(root string) ui.RecallFunc {
	return func(prompt, scope string) (ui.Selection, error) {
		denseFailed, remote := false, false
		run, err := e.selectRecall(root, prompt, scope,
			func(string) { denseFailed = true },
			func(cfg embed.Config) bool {
				remote = cfg.Enabled() && embed.ValidateLoopbackURL(cfg.BaseURL) != nil
				return !remote
			})
		if err != nil {
			return ui.Selection{}, err
		}
		dense := "off"
		switch {
		case remote:
			dense = "skipped_remote"
		case run.options.Dense != nil && !denseFailed:
			dense = "on"
		}
		return ui.Selection{
			Records: run.records, Options: run.options, Picked: run.picked,
			Dense: dense, Close: run.close,
		}, nil
	}
}

// openBrowser hands link to the desktop's URL opener.
func openBrowser(link string) error {
	var candidates [][]string
	switch runtime.GOOS {
	case "darwin":
		candidates = [][]string{{"open", link}}
	case "windows":
		candidates = [][]string{{"rundll32", "url.dll,FileProtocolHandler", link}}
	default: // wslview reaches the Windows browser from WSL
		candidates = [][]string{{"wslview", link}, {"xdg-open", link}}
	}
	var err error
	for _, c := range candidates {
		// Run's error names the program only, never the link with its code.
		if err = exec.Command(c[0], c[1:]...).Run(); err == nil {
			return nil
		}
	}
	return err
}
