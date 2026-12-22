// Package ui serves the local inspector and curator behind `mem ui`: an HTTP
// server bound to the loopback address, a small JSON API and the embedded web
// client.
//
// Everything a record or a log row holds is untrusted text, and private or
// quarantined records are withheld until an explicit reveal (views.go). Errors
// and log lines never carry an absolute path, the token or a prompt. Read
// requests write nothing to the home. The package must not import
// internal/cli; the hook's selection is injected through Options.Recall.
package ui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

//go:embed web
var webFiles embed.FS

// Options configures one server.
type Options struct {
	Root    string // memory home
	Name    string // label shown for the store
	Version string
	// Recall runs the user-prompt hook's selection without writing anything.
	Recall RecallFunc
	// Log receives one line per internal failure; nil discards them.
	Log io.Writer
}

// Selection is one run of the hook's selection code.
type Selection struct {
	Records []store.Record
	// Options are exactly what Picked was selected with.
	Options domain.RetrievalOptions
	Picked  []domain.ScoredRecord
	Dense   string // on, off or skipped_remote
	// Close releases the index; never nil.
	Close func()
}

// RecallFunc selects for one prompt and scope.
type RecallFunc func(prompt, scope string) (Selection, error)

const (
	codeLifetime = 60 * time.Second
	maxJSONBody  = 64 << 10

	contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; " +
		"connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
)

// Server is one running `mem ui`.
type Server struct {
	opt    Options
	ln     net.Listener
	http   *http.Server
	token  string
	assets map[string]asset
	now    func() time.Time
	logw   *log.Logger

	codeMu  sync.Mutex
	code    string // the one live single-use code, "" once used
	expires time.Time

	// writeMu serialises writes and guards undo and handled.
	writeMu sync.Mutex
	closed  bool            // no write may start any more
	undo    []domain.Change // oldest first; holds file bytes in memory only
	handled int
}

type asset struct {
	content     []byte
	contentType string
}

// contentTypes is fixed so the answer does not depend on the OS MIME registry.
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".svg":  "image/svg+xml",
}

// Listen binds 127.0.0.1:port (0 = any free port) and returns a server that
// is ready for Serve.
func Listen(o Options, port int) (*Server, error) {
	if o.Log == nil {
		o.Log = io.Discard
	}
	assets, err := loadAssets()
	if err != nil {
		return nil, err
	}
	token, err := randomToken()
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("ui: listen: %w", err)
	}
	s := &Server{opt: o, ln: ln, token: token, assets: assets, now: time.Now, logw: log.New(o.Log, "mem ui: ", 0)}
	s.http = &http.Server{
		Handler:           s.guard(s.routes()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
		// net/http's own messages can quote request data and stack paths.
		ErrorLog: log.New(noteWriter{s.logw}, "", 0),
	}
	return s, nil
}

// noteWriter replaces whatever net/http wanted to log with one fixed line.
type noteWriter struct{ l *log.Logger }

func (n noteWriter) Write(p []byte) (int, error) {
	n.l.Print("http server error (details withheld)")
	return len(p), nil
}

// Addr is the address the server listens on.
func (s *Server) Addr() net.Addr { return s.ln.Addr() }

// Serve handles requests until Shutdown.
func (s *Server) Serve() error {
	if err := s.http.Serve(s.ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("ui: serve: %w", err)
	}
	return nil
}

// Shutdown stops the server, waiting for running requests until ctx ends and
// then dropping what is left, such as a browser's unused connection. A write
// in progress always finishes.
func (s *Server) Shutdown(ctx context.Context) error {
	err := s.http.Shutdown(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		err = s.http.Close()
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.closed = true // a request still queued on the mutex must not begin
	// Serve may never have run; then the listener is still ours to close.
	if cerr := s.ln.Close(); cerr != nil && !errors.Is(cerr, net.ErrClosed) {
		err = errors.Join(err, cerr)
	}
	return err
}

// NewLink returns a URL carrying a fresh single-use code, valid for 60
// seconds. It replaces any code issued before.
func (s *Server) NewLink() (string, error) {
	code, err := randomToken()
	if err != nil {
		return "", err
	}
	s.codeMu.Lock()
	defer s.codeMu.Unlock()
	s.code, s.expires = code, s.now().Add(codeLifetime)
	return "http://" + s.hosts()[0] + "/#code=" + code, nil
}

// exchange trades the live code for the bearer token, once.
func (s *Server) exchange(code string) (string, bool) {
	s.codeMu.Lock()
	defer s.codeMu.Unlock()
	if s.code == "" || !s.now().Before(s.expires) || subtle.ConstantTimeCompare([]byte(code), []byte(s.code)) != 1 {
		return "", false
	}
	s.code = ""
	return s.token, true
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("ui: random: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func loadAssets() (map[string]asset, error) {
	out := map[string]asset{}
	err := fs.WalkDir(webFiles, "web", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		contentType, ok := contentTypes[path.Ext(p)]
		if !ok {
			return fmt.Errorf("no content type for %s", p)
		}
		content, err := webFiles.ReadFile(p)
		if err != nil {
			return err
		}
		out["/"+strings.TrimPrefix(p, "web/")] = asset{content, contentType}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("ui: embedded assets: %w", err)
	}
	out["/"] = out["/index.html"]
	return out, nil
}

// hosts are the accepted Host values, the printed one first.
func (s *Server) hosts() []string {
	port := strconv.Itoa(s.ln.Addr().(*net.TCPAddr).Port)
	return []string{net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("localhost", port)}
}

// guard applies the rules every request passes, static assets included: the
// security headers, the Host and Origin allow lists, the bearer token on the
// API and panic containment.
func (s *Server) guard(next http.Handler) http.Handler {
	hosts := s.hosts()
	origins := []string{"http://" + hosts[0], "http://" + hosts[1]}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		isAPI := r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/")
		if isAPI {
			h.Set("Cache-Control", "no-store")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		defer func() {
			if v := recover(); v != nil {
				s.logw.Print("panic while handling a request (details withheld)")
				writeError(w, errInternal)
			}
		}()
		// DNS rebinding: a foreign name resolving to loopback still sends
		// its own name as Host.
		if !slices.Contains(hosts, r.Host) {
			writeError(w, apiErr(http.StatusForbidden, "forbidden", "Host ไม่ได้รับอนุญาต"))
			return
		}
		if o, present := r.Header["Origin"]; present && (len(o) != 1 || !slices.Contains(origins, o[0])) {
			writeError(w, apiErr(http.StatusForbidden, "forbidden", "Origin ไม่ได้รับอนุญาต"))
			return
		}
		if isAPI && r.URL.Path != "/api/session" {
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || subtle.ConstantTimeCompare([]byte(token), []byte(s.token)) != 1 {
				writeError(w, apiErr(http.StatusUnauthorized, "unauthorized", "ไม่ได้รับอนุญาต — รัน `mem ui` ใหม่"))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// handler answers one API request with a JSON value or an error.
type handler func(w http.ResponseWriter, r *http.Request) (any, error)

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range []struct {
		pattern, method string
		h               handler
	}{
		{"/api/session", http.MethodPost, s.postSession},
		{"/api/status", http.MethodGet, s.getStatus},
		{"/api/inbox", http.MethodGet, s.getInbox},
		{"/api/records", http.MethodGet, s.getRecords},
		{"/api/records/{id}", http.MethodGet, s.getRecord},
		{"/api/records/{id}/history", http.MethodGet, s.getHistory},
		{"/api/records/{id}/reveal", http.MethodPost, s.postReveal},
		{"/api/records/{id}/action", http.MethodPost, s.postAction},
		{"/api/undo", http.MethodPost, s.postUndo},
		{"/api/recall", http.MethodPost, s.postRecall},
		{"/api/sessions", http.MethodGet, s.getSessions},
	} {
		mux.HandleFunc(rt.pattern, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != rt.method {
				w.Header().Set("Allow", rt.method)
				writeError(w, apiErr(http.StatusMethodNotAllowed, "bad_request", "method ไม่รองรับ"))
				return
			}
			v, err := rt.h(w, r)
			if err != nil {
				s.fail(w, rt.method+" "+rt.pattern, err)
				return
			}
			data, err := json.Marshal(v)
			if err != nil {
				s.fail(w, rt.method+" "+rt.pattern, failed("encode", err))
				return
			}
			writeJSON(w, http.StatusOK, json.RawMessage(data))
		})
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, apiErr(http.StatusNotFound, "not_found", "ไม่พบ endpoint"))
	})
	mux.HandleFunc("/", s.static)
	return mux
}

// static serves the embedded files and nothing else.
func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	a, ok := s.assets[r.URL.Path]
	switch {
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	case !ok:
		http.Error(w, "not found", http.StatusNotFound)
	default:
		w.Header().Set("Content-Type", a.contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(a.content)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(a.content) // the browser went away; nothing to recover
		}
	}
}

// ---------------------------------------------------------------------------
// Errors and JSON
// ---------------------------------------------------------------------------

// apiError is an answer the client may see: a code from the contract and a
// message that names no path, token or prompt.
type apiError struct {
	status        int
	code, message string
}

func (e *apiError) Error() string { return e.code + ": " + e.message }

func apiErr(status int, code, message string) *apiError { return &apiError{status, code, message} }

func badRequest(message string) error { return apiErr(http.StatusBadRequest, "bad_request", message) }

var (
	errInternal = apiErr(http.StatusInternalServerError, "internal", "เกิดข้อผิดพลาดภายใน — ดู terminal ที่รัน mem ui")
	errClosed   = apiErr(http.StatusServiceUnavailable, "internal", "mem ui กำลังปิด")
	errNotFound = apiErr(http.StatusNotFound, "not_found", "ไม่พบ record")
)

// stepError names the step that failed, which is all the log may say about it.
type stepError struct {
	step string
	err  error
}

func (e *stepError) Error() string { return e.step + ": " + e.err.Error() }
func (e *stepError) Unwrap() error { return e.err }

func failed(step string, err error) error { return &stepError{step, err} }

// fail answers with err. Anything that is not an apiError becomes a plain
// internal error, and the log gets the step plus the OS cause only: the full
// text may hold paths or the prompt.
func (s *Server) fail(w http.ResponseWriter, route string, err error) {
	var ae *apiError
	if errors.As(err, &ae) {
		writeError(w, ae)
		return
	}
	step, cause := "request", "details withheld"
	var se *stepError
	if errors.As(err, &se) {
		step = se.step
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		cause = pe.Op + ": " + pe.Err.Error()
	}
	s.logw.Printf("%s: %s failed (%s)", route, step, cause)
	writeError(w, errInternal)
}

func writeError(w http.ResponseWriter, e *apiError) {
	writeJSON(w, e.status, map[string]any{"error": map[string]string{"code": e.code, "message": e.message}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		status = http.StatusInternalServerError
		data = []byte(`{"error":{"code":"internal","message":"encode failed"}}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(data) // the client went away; nothing to recover
}
