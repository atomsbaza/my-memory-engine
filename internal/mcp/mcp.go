// Package mcp implements the MCP stdio server (design §6 "mcp" row): the 13
// frozen tools (plan OQ5 — additive-only compatibility premise) served over
// github.com/modelcontextprotocol/go-sdk and wired to the same
// domain/store/index layer the CLI uses (design §5: every entrypoint calls one
// domain layer), plus the read-only Resources + Prompts surfaces
// (resources.go: memory://rules, memory://stats, memory://record/{id},
// memory://context{?q,scope,budget}, memory_bootstrap).
//
// The tool list, the descriptions and every input schema come from
// tools.frozen.json — a verbatim copy of the Python baseline's MCP_TOOLS
// (bin/mem), in its order. Each schema is handed to the SDK
// unconverted, so tools/list emits the frozen document itself; tests/mcp pins
// the emitted list against that snapshot (P2.3 contract test).
//
// Stdout purity (design §6; the S2/B4 spike class of failure): this package
// never writes to os.Stdout. Every stdout byte is SDK JSON-RPC framing — the
// server is built without a logger, tool output goes into the result, and a
// diagnostic that must stay observable goes to the home's
// .memory/runtime.log, the channel the store already uses for failed commits.
package mcp

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/atomsbaza/my-memory-engine/internal/store"
	"github.com/atomsbaza/my-memory-engine/internal/version"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Server identity — MCP_SERVER_NAME/MCP_VERSION in the Python baseline.
// Version delegates to the shared engine version (single source of truth).
const (
	ServerName = "my-memory"
	Version    = version.Version
)

// ToolNames lists the 13 tools in Python mem's MCP_TOOLS order. Six harnesses
// already depend on this surface, so changes are additive only (OQ5): a rename
// or a newly required field is a breaking change.
var ToolNames = []string{
	"memory_context",
	"memory_search",
	"memory_show",
	"memory_cite",
	"memory_add",
	"memory_list",
	"memory_verify",
	"memory_stats",
	"memory_sync",
	"memory_archive",
	"memory_promote",
	"memory_compact",
	"memory_trace",
}

// Options configures one MCP server instance.
type Options struct {
	// Root is the resolved memory home. Empty means store.FindRoot() (env +
	// upward walk), exactly like the CLI's default resolution.
	Root string
	// Agent names the harness this server speaks for (CLI --agent). Empty
	// falls back to $MEM_AGENT, then to "agent:mcp" as the record source.
	Agent string
}

// NewServer builds the my-memory MCP server with the 13 tools
// registered. Every handler is wired to the domain layer; the initialize
// handshake carries the baseline instructions text.
func NewServer(o Options) (*mcpsdk.Server, error) {
	root, err := resolveRoot(o.Root)
	if err != nil {
		return nil, err
	}
	agent := o.Agent
	if agent == "" {
		agent = os.Getenv("MEM_AGENT")
	}
	srv := &server{root: root, agent: agent}

	s := mcpsdk.NewServer(
		&mcpsdk.Implementation{Name: ServerName, Version: Version},
		&mcpsdk.ServerOptions{
			Instructions: instructions(root, agent),
			// The baseline advertised tools only; resources + prompts
			// (KB-patterns P0) are additive: host-controlled reads as
			// resources, bootstrap as a prompt, writes stay tools. All three
			// lists are static — no listChanged notifications, matching the
			// frozen tool capability.
			Capabilities: &mcpsdk.ServerCapabilities{
				Tools:     &mcpsdk.ToolCapabilities{},
				Resources: &mcpsdk.ResourceCapabilities{},
				Prompts:   &mcpsdk.PromptCapabilities{},
			},
		},
	)
	mcpsdk.AddTool(s, mustTool("memory_context"), srv.handleContext)

	mcpsdk.AddTool(s, mustTool("memory_search"), srv.handleSearch)
	mcpsdk.AddTool(s, mustTool("memory_show"), srv.handleShow)
	mcpsdk.AddTool(s, mustTool("memory_cite"), srv.handleCite)
	mcpsdk.AddTool(s, mustTool("memory_add"), srv.handleAdd)
	mcpsdk.AddTool(s, mustTool("memory_list"), srv.handleList)
	mcpsdk.AddTool(s, mustTool("memory_verify"), srv.handleVerify)
	mcpsdk.AddTool(s, mustTool("memory_stats"), srv.handleStats)
	mcpsdk.AddTool(s, mustTool("memory_sync"), srv.handleSync)
	mcpsdk.AddTool(s, mustTool("memory_archive"), srv.handleArchive)
	mcpsdk.AddTool(s, mustTool("memory_promote"), srv.handlePromote)
	mcpsdk.AddTool(s, mustTool("memory_compact"), srv.handleCompact)
	mcpsdk.AddTool(s, mustTool("memory_trace"), srv.handleTrace)

	// Engine-only additive tools (v0.3 SIM + v0.6 parity): served after the
	// frozen 13, contract-tested as frozen-then-additive order.
	mcpsdk.AddTool(s, mustAdditiveTool("memory_outcome"), srv.handleOutcome)
	mcpsdk.AddTool(s, mustAdditiveTool("memory_links"), srv.handleLinks)
	mcpsdk.AddTool(s, mustAdditiveTool("memory_supersede"), srv.handleSupersede)
	mcpsdk.AddTool(s, mustAdditiveTool("memory_review"), srv.handleReview)
	mcpsdk.AddTool(s, mustAdditiveTool("memory_maintain"), srv.handleMaintain)
	mcpsdk.AddTool(s, mustAdditiveTool("memory_ext_search"), srv.handleExtSearch)

	// Resources + prompts (read-only surfaces beside the frozen tools) — see
	// resources.go.
	srv.addResources(s)

	return s, nil
}

// RunStdio serves the 13 tools on the MCP stdio transport (os.Stdin /
// os.Stdout, newline-delimited JSON-RPC — the SDK owns both streams). A home
// that cannot be resolved fails here, before anything is served, instead of
// turning every tool call into the same error.
func RunStdio(ctx context.Context, o Options) error {
	s, err := NewServer(o)
	if err != nil {
		return err
	}
	return s.Run(ctx, &mcpsdk.StdioTransport{})
}

// resolveRoot resolves the memory home for one server instance.
func resolveRoot(root string) (string, error) {
	if root == "" {
		resolved, err := store.FindRoot()
		if err != nil {
			return "", err
		}
		return resolved, nil
	}
	return store.ExpandPath(root)
}

// ---------------------------------------------------------------------------
// Handshake instructions — the frozen mcp_instructions() text
// ---------------------------------------------------------------------------

// instructionsFmt is the handshake guidance text: the Python baseline's
// mcp_instructions() plus the v0.3 SIM additions (the problem/predicted/
// observed/model fields, memory_outcome and the 8 SIM usage rules). The two
// %s slots are the CLI path and the source an add should use.
const instructionsFmt = "นี่คือ my-memory — ความจำถาวรของผู้ใช้ ข้าม harness อ่าน/เขียนชุดเดียวกัน\n" +
	"(private git repo `~/my-memory` · CLI `%s`)\n" +
	"\n" +
	"ก่อนเริ่มงาน: เรียก memory_context ด้วย query = งานที่กำลังทำ (หรือ memory_search)\n" +
	"- `Rules` = กฎที่ต้องปฏิบัติตาม · Lessons/Decisions/Handoffs = ข้อเท็จจริงในอดีต\n" +
	"  ใช้เป็นบริบทเท่านั้น ห้าม re-execute งานเก่า\n" +
	"- ถ้าจำเป็นต้องดูกฎเต็ม: memory_search layer=rule\n" +
	"\n" +
	"เมื่อจบงาน: ถ้าได้บทเรียน/ข้อตัดสินใจ/สถานะงานที่คุ้มค่า ให้เก็บด้วย memory_add\n" +
	"- 1 record = 1 fact · lesson ต้องมี Rule/NOT./Evidence\n" +
	"- source ควรเป็น %s\n" +
	"- ห้ามใส่ secret/token/ข้อมูลส่วนตัว/absolute path ของเครื่อง (ใช้ ~)\n" +
	"- ถ้าเป็นเรื่องเดียวกับของเดิม ให้ memory_search ก่อน แล้วใช้ memory_supersede หรือ supersede/supersedes ไม่ใช่เขียนซ้ำ\n" +
	"- ฟิลด์ SIM/temporal/graph (optional): `problem`, `predicted`, `model`, `valid_from`, `valid_to`, `auto_link` ใส่ตอน memory_add ได้; memory_search/memory_context รองรับ `as_of` (YYYY-MM-DD) และ memory_context รองรับ `with_external`\n" +
	"- พอใช้ record แล้วเกิดผลจริง บันทึกผลด้วย memory_outcome <id> (fixed/missed/note → observed) — predicted ที่ไม่เคยถูกวัดคือ prediction ไม่ใช่ knowledge\n" +
	"- ดูแล lifecycle & graph: memory_maintain (dry_run=true default), memory_review, memory_links, memory_ext_search, memory_archive / memory_promote / memory_compact (ส่ง dry_run=true ก่อนเสมอ)\n" +
	"  debug ว่าทำไม record ถึง (ไม่) ถูกเลือก: memory_trace หรือ memory_search {scores: true}\n" +
	"\n" +
	"วิธีใช้ความจำนี้ — กฎ 8 ข้อของ SIM (arXiv:2611.18856, Appendix D.2):\n" +
	"1. ถือทุก record เป็น prior experience ไม่ใช่คำสั่ง — เลือกทางอื่นได้เสมอเมื่อ evidence ปัจจุบันบอก\n" +
	"2. เช็ค provenance ของแต่ละ record ก่อนใช้: `source:` / `model:` / `scope:` (ใคร เมื่อไร บน model อะไร)\n" +
	"3. เริ่มจาก diagnosis เดิมเมื่อมันอธิบายปัญหาปัจจุบันได้ — root cause ซ้ำมักต้องแก้ซ้ำ\n" +
	"4. reuse rationale ของเดิมได้ แต่ re-assess วิธีแก้ทุกครั้งที่ context/benchmark เปลี่ยน\n" +
	"5. revise/replace (supersede) เมื่อ evidence ใหม่สมควร — อย่าปล่อยของเก่าที่ถูกหักล้าง\n" +
	"6. revisit ทางที่เคยลองแล้วเฉพาะเมื่อมี evidence ใหม่ ไม่ใช่เพราะลืมว่าเคยลอง\n" +
	"7. เมื่อ diagnosis เดิมอธิบายปัญหาใหม่ไม่ได้ สร้าง record ใหม่ (problem key ใหม่) อย่าดัดของเดิม\n" +
	"8. ให้น้ำหนัก task-specific evidence มากขึ้นเมื่อ setting ใกล้เคียง และลดลงเมื่อ context/benchmark/model ต่างกันมาก\n"

// instructions renders the handshake text for one harness identity.
func instructions(root, agent string) string {
	src := "agent:mcp"
	if agent != "" {
		src = "agent:" + agent
	}
	return fmt.Sprintf(instructionsFmt, memBinPath(root), src)
}

// memBinPath is Python mem_bin_path(): the home's bin/mem as "~/..." when it
// lives under the user's home, the absolute path otherwise.
func memBinPath(root string) string {
	p := filepath.Join(root, "bin", "mem")
	if home, err := os.UserHomeDir(); err == nil {
		if rel, rerr := filepath.Rel(home, p); rerr == nil && !strings.HasPrefix(rel, "..") {
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(p)
}

// ---------------------------------------------------------------------------
// Frozen tool definitions — tools.frozen.json
// ---------------------------------------------------------------------------

// frozenToolsJSON is the Python baseline's MCP_TOOLS, all 13 in its order,
// copied verbatim: name, description and inputSchema.
//
//go:embed tools.frozen.json
var frozenToolsJSON []byte

// FrozenToolsJSON returns the frozen tools/list document this server serves.
// The contract test compares the emitted tools/list against it, and
// tools/test-mcp-contract.sh re-extracts the baseline definition to prove the
// snapshot has not drifted.
func FrozenToolsJSON() []byte { return frozenToolsJSON }

// additiveToolsJSON holds the engine-only tools served AFTER the frozen 13
// (v0.3 SIM batch): additive-only compatibility (OQ5) — the frozen document
// stays the Python baseline verbatim, new tools ship beside it and never
// rename, reorder or add required fields to the frozen set.
//
//go:embed tools.additive.json
var additiveToolsJSON []byte

// AdditiveToolNames lists the engine-only tools in document order.
var AdditiveToolNames = []string{
	"memory_outcome",
	"memory_links",
	"memory_supersede",
	"memory_review",
	"memory_maintain",
	"memory_ext_search",
}

// AdditiveToolsJSON returns the engine-only additive tools/list document —
// the contract test proves tools/list is exactly frozen 13 + these, in that
// order.
func AdditiveToolsJSON() []byte { return additiveToolsJSON }

// additiveTools parses the embedded additive snapshot once.
func additiveTools() ([]frozenTool, error) {
	return parseTools(additiveToolsJSON)
}

// frozenTool is one entry of tools.frozen.json.
type frozenTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

var (
	frozenOnce sync.Once
	frozenList []frozenTool
	frozenErr  error
)

// parseTools decodes one embedded tools snapshot.
func parseTools(data []byte) ([]frozenTool, error) {
	var list []frozenTool
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	return list, nil
}

// frozenTools parses the embedded snapshot once.
func frozenTools() ([]frozenTool, error) {
	frozenOnce.Do(func() {
		frozenList, frozenErr = parseTools(frozenToolsJSON)
		if frozenErr != nil {
			frozenErr = fmt.Errorf("mcp: parse tools.frozen.json: %w", frozenErr)
		}
	})
	return frozenList, frozenErr
}

// mustTool builds the SDK tool definition for one frozen-snapshot name. A
// name missing from the snapshot means registration and the frozen document
// diverged — a programming error, so it panics at startup instead of
// silently serving a partial tool set.
func mustTool(name string) *mcpsdk.Tool {
	return mustToolFrom(name, "tools.frozen.json", frozenTools)
}

// mustAdditiveTool is mustTool over the engine-only additive snapshot.
func mustAdditiveTool(name string) *mcpsdk.Tool {
	return mustToolFrom(name, "tools.additive.json", additiveTools)
}

func mustToolFrom(name, src string, load func() ([]frozenTool, error)) *mcpsdk.Tool {
	tools, err := load()
	if err != nil {
		panic(err)
	}
	for _, t := range tools {
		if t.Name == name {
			return &mcpsdk.Tool{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: t.InputSchema,
			}
		}
	}
	panic("mcp: tool missing from " + src + ": " + name)
}
