// Package embed implements the optional semantic-embedding layer: a Provider
// interface, the disabled ("off") default, and a local Ollama provider.
//
// The engine is local-only by default (NFR-NET-01): off mode performs no
// network calls and no indexing, keeping retrieval byte-identical to the
// pre-embedding engine. Ollama mode adds one local HTTP round trip per query
// and a batched embed pass at reindex time; nothing ever leaves the machine
// (remote providers are explicitly out of scope).
//
// The binary vector codec (little-endian float32 blobs) and cosine similarity
// live in internal/vec so the index package can use them without gaining a
// network-client dependency.
package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/schema"
)

// Mode names accepted in schema/taxonomy.json's embedding block.
const (
	ModeOff         = schema.EmbeddingProviderOff
	ModeOllama      = schema.EmbeddingProviderOllama
	ModeOpenAILocal = schema.EmbeddingProviderOpenAILocal

	// DefaultModel is the embedding model used when the config block omits
	// one. nomic-embed-text is a 768-dim local model (274 MB).
	DefaultModel = schema.EmbeddingDefaultModel

	// DefaultBaseURL is Ollama's default local listen address.
	DefaultBaseURL = schema.EmbeddingDefaultBaseURL

	// DefaultOpenAILocalBaseURL is the default loopback OpenAI-compatible URL.
	DefaultOpenAILocalBaseURL = schema.EmbeddingOpenAILocalDefaultBaseURL

	// MaxBatch is the most texts sent to Ollama in one /api/embed request.
	MaxBatch = 64

	// RequestTimeout bounds each embed HTTP request.
	RequestTimeout = 60 * time.Second
)

// Provider produces one embedding vector per input text. Implementations are
// safe for concurrent use. Dim may return 0 when the dimension is not known
// until the first call (the Ollama provider); callers that need a concrete
// dimension read it from the index meta stamp instead.
type Provider interface {
	Name() string
	Model() string
	Dim() int
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// Config is the parsed taxonomy.json embedding block. The type lives in the
// schema package (network-free layering); the alias keeps embed call sites
// readable.
type Config = schema.EmbeddingConfig

// NewFromConfig returns the provider the config selects, or nil for off/empty
// (nil = the engine's no-embedding default: no network, no dense stream).
func NewFromConfig(cfg Config) Provider {
	switch strings.TrimSpace(strings.ToLower(cfg.Provider)) {
	case "", ModeOff:
		return nil
	case ModeOllama:
		d := cfg.WithDefaults()
		return NewOllama(d.BaseURL, d.Model)
	case ModeOpenAILocal:
		d := cfg.WithDefaults()
		return NewOpenAILocal(d.BaseURL, d.Model)
	default:
		// An unknown provider is a config error, not a silent off — return
		// the error as a provider whose first use fails loudly.
		return errProvider{mode: cfg.Provider}
	}
}

// errProvider surfaces an unsupported provider name at first use instead of
// silently degrading to off.
type errProvider struct{ mode string }

func (e errProvider) Name() string { return e.mode }
func (e errProvider) Model() string {
	return ""
}
func (e errProvider) Dim() int { return 0 }
func (e errProvider) Embed(context.Context, []string) ([][]float32, error) {
	return nil, fmt.Errorf("embed: provider ไม่รู้จัก %q (รองรับ: off, ollama, openai-local)", e.mode)
}

// ---------------------------------------------------------------------------
// Ollama provider
// ---------------------------------------------------------------------------

// Ollama embeds texts through a local Ollama server's /api/embed endpoint.
type Ollama struct {
	baseURL string
	model   string
	client  *http.Client
	dim     int // 0 until the first response fixes it
}

// NewOllama returns a provider for the Ollama server at baseURL (empty =
// DefaultBaseURL) using model (empty = DefaultModel).
func NewOllama(baseURL, model string) *Ollama {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	if model == "" {
		model = DefaultModel
	}
	return &Ollama{
		baseURL: baseURL,
		model:   model,
		client:  loopbackClient(),
	}
}

// Name identifies the provider kind.
func (o *Ollama) Name() string { return ModeOllama }

// Model is the Ollama model string every request sends.
func (o *Ollama) Model() string { return o.model }

// Dim returns the vector dimension observed so far (0 before the first call).
func (o *Ollama) Dim() int { return o.dim }

// Ping checks the server is reachable (embed status); it costs one tiny embed
// request and also fixes Dim.
func (o *Ollama) Ping(ctx context.Context) error {
	_, err := o.Embed(ctx, []string{"ping"})
	return err
}

// embedRequest is the /api/embed request body.
type embedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

// embedResponse is the /api/embed response body.
type embedResponse struct {
	Model      string      `json:"model"`
	Embeddings [][]float32 `json:"embeddings"`
}

// Embed sends texts to Ollama in batches of MaxBatch and returns one vector
// per text, in order. A connection failure returns an actionable error; a
// malformed or ragged response is a hard error, never silently truncated.
func (o *Ollama) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if err := ValidateLoopbackURL(o.baseURL); err != nil {
		return nil, err
	}
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += MaxBatch {
		end := start + MaxBatch
		if end > len(texts) {
			end = len(texts)
		}
		vecs, err := o.embedBatch(ctx, texts[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, vecs...)
	}
	return out, nil
}

func (o *Ollama) embedBatch(ctx context.Context, batch []string) ([][]float32, error) {
	body, err := json.Marshal(embedRequest{Model: o.model, Input: batch})
	if err != nil {
		return nil, fmt.Errorf("embed: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/api/embed", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("embed: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := o.client.Do(req)
	if err != nil {
		return nil, o.netError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embed: ollama %s: HTTP %d (pull ด้วย `ollama pull %s` แล้วลองใหม่)", o.baseURL, resp.StatusCode, o.model)
	}
	var er embedResponse
	if err := json.NewDecoder(resp.Body).Decode(&er); err != nil {
		return nil, fmt.Errorf("embed: decode ollama response: %w", err)
	}
	if len(er.Embeddings) != len(batch) {
		return nil, fmt.Errorf("embed: ollama คืน %d vectors จาก %d inputs — ตอบไม่ครบ", len(er.Embeddings), len(batch))
	}
	for i, v := range er.Embeddings {
		if len(v) == 0 {
			return nil, fmt.Errorf("embed: ollama คืน vector ว่าง (input #%d)", i)
		}
		if o.dim == 0 {
			o.dim = len(v)
		} else if len(v) != o.dim {
			return nil, fmt.Errorf("embed: ollama คืน mixed dims (%d กับ %d) — ตอบไม่สม่ำเสมอ", o.dim, len(v))
		}
	}
	return er.Embeddings, nil
}

// netError turns transport failures into the actionable hint. Connection
// refused means ollama is not running on this machine.
func (o *Ollama) netError(err error) error {
	var opErr *net.OpError
	if errors.As(err, &opErr) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("embed: ollama ไม่ทำงาน — เปิดด้วย `brew services start ollama` หรือ `ollama serve` แล้วลองใหม่ (%s: %v)", o.baseURL, err)
	}
	return fmt.Errorf("embed: ollama %s: %w", o.baseURL, err)
}

// ---------------------------------------------------------------------------
// Loopback only (NFR-NET-01)
// ---------------------------------------------------------------------------

// loopbackClient never follows a redirect: a 307 would resend the texts to
// wherever it points.
func loopbackClient() *http.Client {
	return &http.Client{
		Timeout: RequestTimeout,
		CheckRedirect: func(req *http.Request, _ []*http.Request) error {
			return fmt.Errorf("embed: ไม่ตาม redirect ไปที่ %s", req.URL.Host)
		},
	}
}

// ValidateLoopbackURL enforces NFR-NET-01: local embedders may talk only to
// http/https endpoints on localhost or a loopback IP (127.0.0.0/8, ::1).
func ValidateLoopbackURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("embed: base_url ไม่ถูกต้อง %q: %w", rawURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("embed: base_url ต้องเป็น http หรือ https (ได้ %q)", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("embed: base_url ไม่มี host (%q)", rawURL)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("embed: ไม่อนุญาต base_url ภายนอกเครื่อง %q (NFR-NET-01 อนุญาตเฉพาะ localhost / loopback เท่านั้น)", rawURL)
}

// ---------------------------------------------------------------------------
// OpenAI-compatible local provider
// ---------------------------------------------------------------------------

// OpenAILocal embeds texts via a loopback OpenAI-compatible /v1/embeddings server
// (e.g. LM Studio, llama-server, vLLM).
type OpenAILocal struct {
	baseURL string
	model   string
	client  *http.Client
	dim     atomic.Int64
}

// NewOpenAILocal returns a loopback OpenAI-compatible provider.
func NewOpenAILocal(baseURL, model string) *OpenAILocal {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultOpenAILocalBaseURL
	}
	if model == "" {
		model = DefaultModel
	}
	return &OpenAILocal{
		baseURL: baseURL,
		model:   model,
		client:  loopbackClient(),
	}
}

func (o *OpenAILocal) Name() string  { return ModeOpenAILocal }
func (o *OpenAILocal) Model() string { return o.model }
func (o *OpenAILocal) Dim() int      { return int(o.dim.Load()) }

func (o *OpenAILocal) Ping(ctx context.Context) error {
	_, err := o.Embed(ctx, []string{"ping"})
	return err
}

func (o *OpenAILocal) endpoint() string {
	if strings.HasSuffix(o.baseURL, "/v1") {
		return o.baseURL + "/embeddings"
	}
	return o.baseURL + "/v1/embeddings"
}

type openAIEmbedResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
}

func (o *OpenAILocal) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if err := ValidateLoopbackURL(o.baseURL); err != nil {
		return nil, err
	}
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += MaxBatch {
		end := start + MaxBatch
		if end > len(texts) {
			end = len(texts)
		}
		vecs, err := o.embedBatch(ctx, texts[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, vecs...)
	}
	return out, nil
}

func (o *OpenAILocal) embedBatch(ctx context.Context, batch []string) ([][]float32, error) {
	body, err := json.Marshal(embedRequest{Model: o.model, Input: batch})
	if err != nil {
		return nil, fmt.Errorf("embed: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.endpoint(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("embed: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := o.client.Do(req)
	if err != nil {
		var opErr *net.OpError
		if errors.As(err, &opErr) || errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("embed: openai-local ไม่ตอบสนองที่ %s (%v)", o.baseURL, err)
		}
		return nil, fmt.Errorf("embed: openai-local %s: %w", o.baseURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embed: openai-local %s: HTTP %d", o.endpoint(), resp.StatusCode)
	}
	var er openAIEmbedResponse
	if err := json.NewDecoder(resp.Body).Decode(&er); err != nil {
		return nil, fmt.Errorf("embed: decode openai-local response: %w", err)
	}
	if len(er.Data) != len(batch) {
		return nil, fmt.Errorf("embed: openai-local คืน %d vectors จาก %d inputs — ตอบไม่ครบ", len(er.Data), len(batch))
	}
	out := make([][]float32, len(batch))
	seen := make([]bool, len(batch))
	for _, item := range er.Data {
		if item.Index < 0 || item.Index >= len(batch) {
			return nil, fmt.Errorf("embed: openai-local index %d นอกช่วง [0,%d)", item.Index, len(batch))
		}
		if seen[item.Index] {
			return nil, fmt.Errorf("embed: openai-local index ซ้ำ %d", item.Index)
		}
		if len(item.Embedding) == 0 {
			return nil, fmt.Errorf("embed: openai-local คืน vector ว่าง (index %d)", item.Index)
		}
		curDim := int(o.dim.Load())
		if curDim == 0 {
			o.dim.CompareAndSwap(0, int64(len(item.Embedding)))
			curDim = int(o.dim.Load())
		}
		if len(item.Embedding) != curDim {
			return nil, fmt.Errorf("embed: openai-local คืน mixed dims (%d กับ %d)", curDim, len(item.Embedding))
		}
		seen[item.Index] = true
		out[item.Index] = item.Embedding
	}
	return out, nil
}
