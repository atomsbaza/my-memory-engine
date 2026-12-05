package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/atomsbaza/my-memory-engine/internal/ext"
	"github.com/atomsbaza/my-memory-engine/internal/store"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// fixtureSrc is the synthetic home every test copies (records + taxonomy; never
// the real ~/my-memory).
const fixtureSrc = "../../testdata/domain/home"

// fixtureHome copies the synthetic home into a temp dir and — unless bare is
// set — makes it a git repo with one baseline commit, so the write path and
// memory_sync exercise their real behaviour.
func fixtureHome(t *testing.T, bare bool) string {
	t.Helper()
	dst := t.TempDir()
	if err := filepath.WalkDir(fixtureSrc, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, rerr := filepath.Rel(fixtureSrc, p)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		return os.WriteFile(target, data, 0o644)
	}); err != nil {
		t.Fatalf("copy fixture: %v", err)
	}
	// The server resolves the home through store.ExpandPath (symlink-free), so
	// the fixture path must be resolved too or the instructions text differs
	// from what the test computes from its own root string.
	if resolved, rerr := filepath.EvalSymlinks(dst); rerr == nil {
		dst = resolved
	}
	if bare {
		return dst
	}
	git(t, dst, "init", "-q")
	git(t, dst, "config", "user.email", "test@example.invalid")
	git(t, dst, "config", "user.name", "test")
	git(t, dst, "add", "-A")
	git(t, dst, "commit", "-q", "-m", "fixture baseline")
	return dst
}

// git runs one git command against dir and fails the test on error.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// newSession starts the server against root plus a test client over in-memory
// transports, which performs the real initialize handshake.
func newSession(t *testing.T, root string) *mcpsdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	clientTransport, serverTransport := mcpsdk.NewInMemoryTransports()

	srv, err := NewServer(Options{Root: root, Agent: "test-harness"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	serverSession, err := srv.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { serverSession.Close() })

	cs, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "mcp-contract-test"}, nil).
		Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect/initialize: %v", err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// callTool performs one tools/call and returns the first text content.
func callTool(t *testing.T, cs *mcpsdk.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("tools/call %s: transport error: %v", name, err)
	}
	if len(res.Content) == 0 {
		return "", res.IsError
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("%s: content[0] is %T, want *TextContent", name, res.Content[0])
	}
	return text.Text, res.IsError
}

// TestInitializeHandshake: the handshake must present the baseline identity,
// a negotiated protocol version and the frozen instructions text.
func TestInitializeHandshake(t *testing.T) {
	root := fixtureHome(t, false)
	cs := newSession(t, root)

	ir := cs.InitializeResult()
	if ir == nil {
		t.Fatal("initialize result is nil — handshake did not complete")
	}
	if ir.ServerInfo.Name != ServerName {
		t.Errorf("server name = %q, want %q", ir.ServerInfo.Name, ServerName)
	}
	if ir.ServerInfo.Version != Version {
		t.Errorf("server version = %q, want %q", ir.ServerInfo.Version, Version)
	}
	if ir.ProtocolVersion == "" {
		t.Error("protocol version is empty — negotiation did not happen")
	}
	want := instructions(root, "test-harness")
	if ir.Instructions != want {
		t.Errorf("instructions mismatch\n got: %q\nwant: %q", ir.Instructions, want)
	}
	if !strings.Contains(ir.Instructions, "source ควรเป็น agent:test-harness") {
		t.Errorf("instructions do not name the harness source:\n%s", ir.Instructions)
	}
}

// TestInstructionsShape pins the parts of the frozen handshake text harnesses
// read: the repo pointer, the CLI path and both workflow reminders.
func TestInstructionsShape(t *testing.T) {
	got := instructions("/tmp/not-under-home", "")
	for _, want := range []string{
		"นี่คือ my-memory",
		"(private git repo `~/my-memory` · CLI `/tmp/not-under-home/bin/mem`)",
		"เรียก memory_context",
		"memory_add",
		"source ควรเป็น agent:mcp",
		"memory_trace",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("instructions missing %q", want)
		}
	}
	if !strings.HasSuffix(got, "\n") {
		t.Error("instructions lost the baseline's trailing newline")
	}
}

// TestToolsListMatchesFrozenSnapshot: tools/list must be the frozen document
// plus the engine-only additive tools — same 13 frozen names in registry
// order, same descriptions, same input schemas, then the additive set.
func TestToolsListMatchesFrozenSnapshot(t *testing.T) {
	cs := newSession(t, fixtureHome(t, false))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	frozen, err := frozenTools()
	if err != nil {
		t.Fatalf("frozen tools: %v", err)
	}
	additive, err := additiveTools()
	if err != nil {
		t.Fatalf("additive tools: %v", err)
	}
	wantTotal := len(frozen) + len(additive)
	if len(frozen) != 13 || len(additive) != 6 || len(res.Tools) != wantTotal {
		names := make([]string, len(res.Tools))
		for i, tool := range res.Tools {
			names[i] = tool.Name
		}
		t.Fatalf("tools/list returned %d tools (%v), want %d (13 frozen + %d additive)",
			len(res.Tools), names, wantTotal, len(additive))
	}

	// The served set is exactly frozen ∪ additive, each byte-equal to its
	// snapshot (the SDK returns tools in its own order, so match by name).
	emitted := make(map[string]*mcpsdk.Tool, len(res.Tools))
	for _, tool := range res.Tools {
		emitted[tool.Name] = tool
	}
	for _, want := range append(append([]frozenTool(nil), frozen...), additive...) {
		got, ok := emitted[want.Name]
		if !ok {
			t.Errorf("tool %q missing from tools/list", want.Name)
			continue
		}
		if got.Description != want.Description {
			t.Errorf("%s: description = %q, want %q", want.Name, got.Description, want.Description)
		}
		gotSchema, err := json.Marshal(got.InputSchema)
		if err != nil {
			t.Fatalf("%s: marshal emitted schema: %v", want.Name, err)
		}
		if !jsonEqual(t, gotSchema, want.InputSchema) {
			t.Errorf("%s: inputSchema drifted from its snapshot", want.Name)
		}
	}
}

// TestAdditiveToolContract pins the engine-only additive tool surface
// independently of the snapshot file: all 6 additive tools match AdditiveToolNames,
// keep their required lists, and never collide with the frozen 13.
func TestAdditiveToolContract(t *testing.T) {
	additive, err := additiveTools()
	if err != nil {
		t.Fatalf("additive tools: %v", err)
	}
	if len(additive) != len(AdditiveToolNames) {
		t.Fatalf("additive snapshot count = %d, want %d", len(additive), len(AdditiveToolNames))
	}
	wantReq := map[string][]string{
		"memory_outcome":    {"id"},
		"memory_links":      {"id"},
		"memory_supersede":  {"old_id", "with_id"},
		"memory_review":     nil,
		"memory_maintain":   nil,
		"memory_ext_search": {"query"},
	}
	frozen, err := frozenTools()
	if err != nil {
		t.Fatal(err)
	}
	frozenSet := make(map[string]bool, len(frozen))
	for _, f := range frozen {
		frozenSet[f.Name] = true
	}
	for i, tool := range additive {
		if tool.Name != AdditiveToolNames[i] {
			t.Errorf("additive[%d] = %q, want %q", i, tool.Name, AdditiveToolNames[i])
		}
		if frozenSet[tool.Name] {
			t.Fatalf("%s must live in the additive snapshot, not the frozen one", tool.Name)
		}
		var schema struct {
			Required   []string                   `json:"required"`
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatalf("parse %s schema: %v", tool.Name, err)
		}
		if !slices.Equal(schema.Required, wantReq[tool.Name]) {
			t.Errorf("%s required = %v, want %v", tool.Name, schema.Required, wantReq[tool.Name])
		}
	}
}

// TestFrozenRequiredAndProperties pins the frozen argument contract
// independently of the snapshot file: a renamed or dropped argument would
// break the six installed harnesses, so the expected surface is spelled out.
func TestFrozenRequiredAndProperties(t *testing.T) {
	want := map[string]struct {
		required []string
		props    []string
	}{
		"memory_context": {nil, []string{"budget", "no_touch", "project", "query", "scope"}},
		"memory_search":  {[]string{"query"}, []string{"include_inactive", "layer", "limit", "query", "scope", "scores"}},
		"memory_show":    {[]string{"id"}, []string{"id"}},
		"memory_cite":    {[]string{"id"}, []string{"id"}},
		"memory_add": {[]string{"text"}, []string{
			"confidence", "decay", "evidence", "expires", "force", "half_life",
			"layer", "scope", "sensitivity", "source", "supersede", "supersedes", "tags", "text", "title",
		}},
		"memory_list":    {nil, []string{"layer", "limit", "scope"}},
		"memory_verify":  {nil, nil},
		"memory_stats":   {nil, nil},
		"memory_sync":    {nil, []string{"message", "no_push"}},
		"memory_archive": {nil, []string{"dry_run", "threshold"}},
		"memory_promote": {nil, []string{"dry_run", "force", "min_uses"}},
		"memory_compact": {nil, []string{"days", "dry_run", "min_group"}},
		"memory_trace":   {[]string{"query"}, []string{"limit", "query", "scope"}},
	}
	frozen, err := frozenTools()
	if err != nil {
		t.Fatalf("frozen tools: %v", err)
	}
	if len(frozen) != len(want) {
		t.Fatalf("frozen snapshot has %d tools, contract expects %d", len(frozen), len(want))
	}
	for _, tool := range frozen {
		exp, ok := want[tool.Name]
		if !ok {
			t.Errorf("unexpected tool in frozen snapshot: %s", tool.Name)
			continue
		}
		var schema struct {
			Required   []string                   `json:"required"`
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatalf("%s: parse frozen schema: %v", tool.Name, err)
		}
		gotRequired := schema.Required
		if gotRequired == nil {
			gotRequired = []string{}
		}
		wantRequired := exp.required
		if wantRequired == nil {
			wantRequired = []string{}
		}
		if !slices.Equal(gotRequired, wantRequired) {
			t.Errorf("%s: required = %v, want %v", tool.Name, gotRequired, wantRequired)
		}
		gotProps := make([]string, 0, len(schema.Properties))
		for k := range schema.Properties {
			gotProps = append(gotProps, k)
		}
		slices.Sort(gotProps)
		wantProps := slices.Clone(exp.props)
		slices.Sort(wantProps)
		if !slices.Equal(gotProps, wantProps) {
			t.Errorf("%s: properties = %v, want %v", tool.Name, gotProps, wantProps)
		}
	}
}

// TestToolCallsWired proves every one of the 13 tools reaches the domain layer
// and returns the CLI-shaped text (not a stub).
func TestToolCallsWired(t *testing.T) {
	root := fixtureHome(t, false)
	cs := newSession(t, root)

	t.Run("memory_context", func(t *testing.T) {
		text, isErr := callTool(t, cs, "memory_context", map[string]any{
			"query": "artifact", "no_touch": true,
		})
		if isErr {
			t.Fatalf("memory_context returned an error: %s", text)
		}
		for _, want := range []string{"[Memory — ความจำถาวรของผู้ใช้", "## Rules (MUST follow)", "[End of memory]"} {
			if !strings.Contains(text, want) {
				t.Errorf("context output missing %q\n%s", want, text)
			}
		}
		// The injection is logged like the CLI's session-start event.
		data, err := os.ReadFile(filepath.Join(root, "ops", "recall-log.jsonl"))
		if err != nil {
			t.Fatalf("read recall log: %v", err)
		}
		if !strings.Contains(string(data), `"type":"inject"`) {
			t.Errorf("recall log has no inject row:\n%s", data)
		}
	})

	t.Run("memory_search", func(t *testing.T) {
		text, isErr := callTool(t, cs, "memory_search", map[string]any{
			"query": "artifact", "scores": true,
		})
		if isErr {
			t.Fatalf("memory_search returned an error: %s", text)
		}
		if !strings.Contains(text, "rule.aaaa0001") {
			t.Errorf("search for the fixture rule returned:\n%s", text)
		}
		if !strings.Contains(text, "rrf_score=") {
			t.Errorf("scores=true did not expose the RRF breakdown:\n%s", text)
		}
	})

	t.Run("memory_show", func(t *testing.T) {
		text, isErr := callTool(t, cs, "memory_show", map[string]any{"id": "rule.aaaa0001"})
		if isErr {
			t.Fatalf("memory_show returned an error: %s", text)
		}
		if !strings.Contains(text, "id: rule.aaaa0001") || !strings.Contains(text, "sensitivity: internal") {
			t.Errorf("show did not return the record file:\n%s", text)
		}
	})

	t.Run("memory_cite", func(t *testing.T) {
		text, isErr := callTool(t, cs, "memory_cite", map[string]any{"id": "rule.aaaa0001"})
		if isErr {
			t.Fatalf("memory_cite returned an error: %s", text)
		}
		if strings.TrimSpace(text) != "rule.aaaa0001" {
			t.Fatalf("cite output = %q, want the full id", text)
		}
		data, err := os.ReadFile(filepath.Join(root, "rules", "always-verify-on-disk-rule.aaaa0001.md"))
		if err != nil {
			t.Fatalf("read cited record: %v", err)
		}
		// uses was absent in the fixture, so the first cite must land on 1.
		if !strings.Contains(string(data), "uses: 1") {
			t.Errorf("cite did not bump uses:\n%s", data)
		}
		log, err := os.ReadFile(filepath.Join(root, "ops", "recall-log.jsonl"))
		if err != nil {
			t.Fatalf("read recall log: %v", err)
		}
		if !strings.Contains(string(log), `"type":"cite"`) {
			t.Errorf("recall log has no cite row:\n%s", log)
		}
	})

	t.Run("memory_add", func(t *testing.T) {
		body := "**Rule.** MCP adapter test record.\n**NOT.** ไม่เขียนซ้ำ\n**Evidence.** adapter test"
		text, isErr := callTool(t, cs, "memory_add", map[string]any{
			"text": body, "layer": "lesson", "scope": "global", "title": "mcp adapter test record",
		})
		if isErr {
			t.Fatalf("memory_add returned an error: %s", text)
		}
		fields := strings.Split(strings.TrimSpace(text), "\t")
		if len(fields) < 2 {
			t.Fatalf("add output = %q, want <id>\\t<rel>", text)
		}
		if !regexp.MustCompile(`^lesson\.[0-9a-f]{8,16}$`).MatchString(fields[0]) {
			t.Errorf("add id = %q, want lesson.<hex>", fields[0])
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(fields[1])))
		if err != nil {
			t.Fatalf("record not on disk at %s: %v", fields[1], err)
		}
		for _, want := range []string{"source: agent:test-harness", "layer: lesson", "MCP adapter test record"} {
			if !strings.Contains(string(data), want) {
				t.Errorf("written record missing %q:\n%s", want, data)
			}
		}
	})

	t.Run("memory_list", func(t *testing.T) {
		text, isErr := callTool(t, cs, "memory_list", map[string]any{})
		if isErr {
			t.Fatalf("memory_list returned an error: %s", text)
		}
		if !strings.Contains(text, "rule.aaaa0001") || !strings.Contains(text, "[rule/global/active]") {
			t.Errorf("list output missing the fixture rule:\n%s", text)
		}
	})

	t.Run("memory_verify", func(t *testing.T) {
		text, isErr := callTool(t, cs, "memory_verify", map[string]any{})
		if isErr {
			t.Fatalf("memory_verify reported problems on the clean fixture: %s", text)
		}
		if !strings.Contains(text, "0 problems") || !strings.Contains(text, "records · ") {
			t.Errorf("verify summary missing:\n%s", text)
		}
	})

	t.Run("memory_stats", func(t *testing.T) {
		text, isErr := callTool(t, cs, "memory_stats", map[string]any{})
		if isErr {
			t.Fatalf("memory_stats returned an error: %s", text)
		}
		for _, want := range []string{"records ", "by layer:", "by source:", "harness coverage"} {
			if !strings.Contains(text, want) {
				t.Errorf("stats output missing %q:\n%s", want, text)
			}
		}
	})

	t.Run("memory_sync", func(t *testing.T) {
		text, isErr := callTool(t, cs, "memory_sync", map[string]any{"no_push": true, "message": "mcp test sync"})
		if isErr {
			t.Fatalf("memory_sync returned an error: %s", text)
		}
		if !strings.Contains(text, "committed") && !strings.Contains(text, "ไม่มีอะไรเปลี่ยน") {
			t.Errorf("sync output = %q, want a commit summary", text)
		}
	})

	t.Run("memory_archive", func(t *testing.T) {
		text, isErr := callTool(t, cs, "memory_archive", map[string]any{"dry_run": true})
		if isErr {
			t.Fatalf("memory_archive returned an error: %s", text)
		}
		// The fixture's 2026-01-01 records are long past their half-life, so the
		// dry run must list candidates and summarise without moving anything.
		if !strings.Contains(text, "DRY  lesson.bbbb0001  S=") {
			t.Errorf("archive dry run did not list the stale lesson:\n%s", text)
		}
		if !strings.Contains(text, "candidates (threshold 0.15) — ยังไม่ย้าย") {
			t.Errorf("archive dry-run summary missing:\n%s", text)
		}
		if _, err := os.Stat(filepath.Join(root, "_archive")); !os.IsNotExist(err) {
			t.Errorf("dry run created _archive/ (err=%v)", err)
		}
	})

	t.Run("memory_promote", func(t *testing.T) {
		text, isErr := callTool(t, cs, "memory_promote", map[string]any{"dry_run": true})
		if isErr {
			t.Fatalf("memory_promote returned an error: %s", text)
		}
		// No fixture lesson carries uses/successes, so strict mode finds nothing.
		if !strings.Contains(text, "dry-run: 0 candidates (min-uses 3, strict (successes==uses>0)) — ยังไม่เขียน") {
			t.Errorf("promote dry-run summary missing:\n%s", text)
		}
	})

	t.Run("memory_compact", func(t *testing.T) {
		text, isErr := callTool(t, cs, "memory_compact", map[string]any{"dry_run": true})
		if isErr {
			t.Fatalf("memory_compact returned an error: %s", text)
		}
		if !strings.Contains(text, "groups (>= 3 handoffs, older than 7d) — ยังไม่เขียน") {
			t.Errorf("compact dry-run summary missing:\n%s", text)
		}
	})

	t.Run("memory_trace", func(t *testing.T) {
		text, isErr := callTool(t, cs, "memory_trace", map[string]any{"query": "artifact", "limit": 5})
		if isErr {
			t.Fatalf("memory_trace returned an error: %s", text)
		}
		for _, want := range []string{
			"trace 'artifact' · limit 5",
			"tokens:",
			"RRF: K=60",
			"rrf_score=",
			"half_life=",
			"layer allocation",
			"  total     cap ",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("trace output missing %q\n%s", want, text)
			}
		}
	})
}

// TestMalformedInputRejected covers the negative side: schema violations the
// SDK rejects before the handler, and the baseline's own explicit refusals.
func TestMalformedInputRejected(t *testing.T) {
	cs := newSession(t, fixtureHome(t, false))

	cases := []struct {
		name string
		args map[string]any
	}{
		{"memory_search", map[string]any{}},
		{"memory_show", map[string]any{}},
		{"memory_add", map[string]any{}},
		{"memory_trace", map[string]any{}},
		{"memory_show", map[string]any{"id": ""}},
		{"memory_add", map[string]any{"text": "   "}},
		{"memory_trace", map[string]any{"query": "  "}},
		{"memory_search", map[string]any{"query": "artifact", "limit": "many"}},
	}
	for _, tc := range cases {
		text, isErr := callTool(t, cs, tc.name, tc.args)
		if !isErr {
			t.Errorf("%s%v was accepted, want a tool error (text: %q)", tc.name, tc.args, text)
		}
		if strings.TrimSpace(text) == "" {
			t.Errorf("%s%v: empty error text — the caller cannot see why", tc.name, tc.args)
		}
	}

	// A tool outside the served set must not be served.
	if res, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{
		Name: "memory_unknown", Arguments: map[string]any{},
	}); err == nil && !res.IsError {
		t.Error("memory_unknown (not in the tool set) was served, want a protocol error")
	}
}

// TestNotFoundRecordIsAnError: memory_show on a missing id must fail loudly.
func TestNotFoundRecordIsAnError(t *testing.T) {
	cs := newSession(t, fixtureHome(t, false))
	text, isErr := callTool(t, cs, "memory_show", map[string]any{"id": "lesson.deadbeef"})
	if !isErr {
		t.Fatalf("show of a missing record was accepted: %q", text)
	}
	if !strings.Contains(text, "ไม่พบ record") {
		t.Errorf("error text = %q, want the missing-record message", text)
	}
}

// TestFrozenSnapshotIsNineExactTools guards the snapshot file itself.
func TestFrozenSnapshotIsNineExactTools(t *testing.T) {
	frozen, err := frozenTools()
	if err != nil {
		t.Fatalf("frozen tools: %v", err)
	}
	got := make([]string, len(frozen))
	for i, tool := range frozen {
		got[i] = tool.Name
	}
	if !slices.Equal(got, ToolNames) {
		t.Errorf("frozen snapshot order = %v, want the registry order %v", got, ToolNames)
	}
}

// ---------------------------------------------------------------------------
// Resources + Prompts (KB-patterns P0) — read-only surfaces beside the tools
// ---------------------------------------------------------------------------

// TestCapabilitiesAdvertiseResourcesAndPrompts: the initialize handshake now
// advertises resources and prompts beside tools (additive — tools stay frozen).
func TestCapabilitiesAdvertiseResourcesAndPrompts(t *testing.T) {
	cs := newSession(t, fixtureHome(t, false))
	ir := cs.InitializeResult()
	if ir == nil || ir.Capabilities == nil {
		t.Fatal("initialize result carries no capabilities")
	}
	if ir.Capabilities.Resources == nil {
		t.Error("capabilities do not advertise resources")
	}
	if ir.Capabilities.Resources != nil && ir.Capabilities.Resources.ListChanged {
		t.Error("resource list is static — listChanged must not be advertised")
	}
	if ir.Capabilities.Prompts == nil {
		t.Error("capabilities do not advertise prompts")
	}
	if ir.Capabilities.Prompts != nil && ir.Capabilities.Prompts.ListChanged {
		t.Error("prompt list is static — listChanged must not be advertised")
	}
	if ir.Capabilities.Tools == nil {
		t.Error("tools capability disappeared — the tool surface must stay frozen")
	}
}

// TestResourcesListStaticAndTemplates: resources/list carries the 2 static
// resources; resources/templates/list carries the 2 parameterized templates.
func TestResourcesListStaticAndTemplates(t *testing.T) {
	cs := newSession(t, fixtureHome(t, false))
	res, err := cs.ListResources(context.Background(), nil)
	if err != nil {
		t.Fatalf("resources/list: %v", err)
	}
	uris := map[string]bool{}
	for _, r := range res.Resources {
		uris[r.URI] = true
	}
	if !uris[RulesURI] || !uris[StatsURI] || len(res.Resources) != 2 {
		t.Fatalf("resources/list = %v, want exactly memory://rules + memory://stats", uris)
	}

	tmpls, err := cs.ListResourceTemplates(context.Background(), nil)
	if err != nil {
		t.Fatalf("resources/templates/list: %v", err)
	}
	got := map[string]bool{}
	for _, rt := range tmpls.ResourceTemplates {
		got[rt.URITemplate] = true
	}
	if !got[RecordURITemplate] || !got[ContextURITemplate] || !got[ExternalURITemplate] || len(tmpls.ResourceTemplates) != 3 {
		t.Fatalf("resource templates = %v, want record + context + external", got)
	}
}

// TestRulesResource: memory://rules is markdown carrying every active rule id.
func TestRulesResource(t *testing.T) {
	cs := newSession(t, fixtureHome(t, false))
	res, err := cs.ReadResource(context.Background(), &mcpsdk.ReadResourceParams{URI: RulesURI})
	if err != nil {
		t.Fatalf("resources/read %s: %v", RulesURI, err)
	}
	if len(res.Contents) != 1 {
		t.Fatalf("contents = %d, want 1", len(res.Contents))
	}
	c := res.Contents[0]
	if c.MIMEType != "text/markdown" {
		t.Errorf("mimeType = %q, want text/markdown", c.MIMEType)
	}
	for _, id := range []string{"rule.aaaa0001", "rule.aaaa0002"} {
		if !strings.Contains(c.Text, id) {
			t.Errorf("rules resource missing active rule %s:\n%s", id, c.Text)
		}
	}
	if !strings.Contains(c.Text, "## rule.aaaa0001 —") {
		t.Errorf("rules resource does not render id + title sections:\n%s", c.Text)
	}
}

// TestStatsResource: memory://stats serves the memory_stats payload as JSON.
func TestStatsResource(t *testing.T) {
	cs := newSession(t, fixtureHome(t, false))
	res, err := cs.ReadResource(context.Background(), &mcpsdk.ReadResourceParams{URI: StatsURI})
	if err != nil {
		t.Fatalf("resources/read %s: %v", StatsURI, err)
	}
	c := res.Contents[0]
	if c.MIMEType != "application/json" {
		t.Errorf("mimeType = %q, want application/json", c.MIMEType)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(c.Text), &doc); err != nil {
		t.Fatalf("stats resource is not JSON: %v\n%s", err, c.Text)
	}
	if _, ok := doc["Records"]; !ok {
		t.Errorf("stats JSON missing Records: %v", doc)
	}
	// Same payload as the tool: the record count matches the tool's first line.
	text, isErr := callTool(t, cs, "memory_stats", map[string]any{})
	if isErr {
		t.Fatalf("memory_stats errored: %q", text)
	}
	if n, _ := doc["Records"].(float64); !strings.HasPrefix(text, fmt.Sprintf("records %d", int(n))) {
		t.Errorf("stats resource Records=%v disagrees with tool output %q", doc["Records"], firstLine(text))
	}
}

// TestRecordResourceResolvesPrefix: memory://record/<prefix> returns the full
// record file; an unknown id is a loud resource error.
func TestRecordResourceResolvesPrefix(t *testing.T) {
	root := fixtureHome(t, false)
	cs := newSession(t, root)
	res, err := cs.ReadResource(context.Background(), &mcpsdk.ReadResourceParams{URI: "memory://record/rule.aaaa00"})
	if err != nil {
		t.Fatalf("resources/read memory://record/rule.aaaa00: %v", err)
	}
	if !strings.Contains(res.Contents[0].Text, "id: rule.aaaa0001") {
		t.Errorf("record resource did not resolve the prefix to the record file:\n%s", res.Contents[0].Text)
	}

	if _, err := cs.ReadResource(context.Background(), &mcpsdk.ReadResourceParams{URI: "memory://record/rule.deadbeef"}); err == nil {
		t.Fatal("unknown record id must be a resource error")
	} else if !strings.Contains(err.Error(), "ไม่พบ record") {
		t.Errorf("error = %v, want the missing-record message", err)
	}
}

// TestContextResource: memory://context?q=… returns the budgeted pack with a
// provenance header of included ids; the read never touches last_used.
func TestContextResource(t *testing.T) {
	root := fixtureHome(t, false)
	cs := newSession(t, root)
	before := frontDates(t, root)

	// Query values must be RFC 3986 percent-encoded (space = %20) — the
	// template matcher does not accept form-encoded '+'.
	uri := "memory://context?q=alpha%20bravo%20charlie&scope=global&budget=20000"
	res, err := cs.ReadResource(context.Background(), &mcpsdk.ReadResourceParams{URI: uri})
	if err != nil {
		t.Fatalf("resources/read %s: %v", uri, err)
	}
	text := res.Contents[0].Text
	if !strings.Contains(text, "provenance: ") {
		t.Errorf("context resource has no provenance header:\n%s", text)
	}
	if !strings.Contains(text, "lesson.bbbb0001") {
		t.Errorf("pack/provenance should surface lesson.bbbb0001 for its own title query:\n%s", text)
	}
	if !strings.HasPrefix(text, "# memory context — scope global · budget 20000") {
		t.Errorf("context header missing or wrong:\n%s", firstLine(text))
	}

	// Read-only proof: last_used/created front-matter is byte-identical.
	if after := frontDates(t, root); !reflect.DeepEqual(before, after) {
		t.Error("context resource read mutated record front-matter (must be no_touch)")
	}
}

// TestContextResourceBudgetClamp: an out-of-range budget is clamped into
// [500, 20000]; a non-numeric budget is a loud error.
func TestContextResourceBudgetClamp(t *testing.T) {
	cs := newSession(t, fixtureHome(t, false))
	for _, tc := range []struct {
		budget, want string
	}{
		{"10", "500"},       // below the floor → clamped up
		{"999999", "20000"}, // above the ceiling → clamped down
		{"1200", "1200"},    // in range → as-is
	} {
		uri := "memory://context?q=test&budget=" + tc.budget
		res, err := cs.ReadResource(context.Background(), &mcpsdk.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("budget %s: %v", tc.budget, err)
		}
		if head := firstLine(res.Contents[0].Text); !strings.Contains(head, "budget "+tc.want) {
			t.Errorf("budget %s rendered %q, want clamped to %s", tc.budget, head, tc.want)
		}
	}
	uri := "memory://context?q=test&budget=many"
	if _, err := cs.ReadResource(context.Background(), &mcpsdk.ReadResourceParams{URI: uri}); err == nil {
		t.Error("non-numeric budget must be a resource error")
	}
}

func TestExternalResource(t *testing.T) {
	home := fixtureHome(t, false)
	vault := t.TempDir()
	if err := os.WriteFile(filepath.Join(vault, "guide.md"), []byte("# Deploy\nUse GoReleaser for tagged builds\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ext.AddVault(home, "notes", vault); err != nil {
		t.Fatalf("AddVault: %v", err)
	}
	if _, err := ext.Reindex(home, ""); err != nil {
		t.Fatalf("Reindex: %v", err)
	}

	cs := newSession(t, home)
	res, err := cs.ReadResource(context.Background(), &mcpsdk.ReadResourceParams{URI: "memory://external?q=GoReleaser&limit=5"})
	if err != nil {
		t.Fatalf("resources/read external: %v", err)
	}
	if len(res.Contents) != 1 || !strings.Contains(res.Contents[0].Text, "guide.md") {
		t.Fatalf("unexpected external resource payload: %+v", res.Contents)
	}
}

func TestContextResourceAsOf(t *testing.T) {
	home := fixtureHome(t, false)
	oldRec := "---\nid: lesson.1111aaaa\nlayer: lesson\nscope: global\nstatus: superseded\nsensitivity: internal\ncreated: 2026-10-01\nvalid_from: 2026-10-01\nvalid_to: 2026-11-01\nsuperseded_by: lesson.2222bbbb\nsource: test\ntitle: Old Alpha\nsummary: Old Alpha\n---\n\nLegacy alpha protocol\n"
	newRec := "---\nid: lesson.2222bbbb\nlayer: lesson\nscope: global\nstatus: active\nsensitivity: internal\ncreated: 2026-11-01\nvalid_from: 2026-11-01\nsupersedes: lesson.1111aaaa\nsource: test\ntitle: New Alpha\nsummary: New Alpha\n---\n\nModern alpha protocol\n"
	if err := os.WriteFile(filepath.Join(home, "lessons", "old-alpha.md"), []byte(oldRec), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "lessons", "new-alpha.md"), []byte(newRec), 0o644); err != nil {
		t.Fatal(err)
	}

	cs := newSession(t, home)
	res, err := cs.ReadResource(context.Background(), &mcpsdk.ReadResourceParams{
		URI: "memory://context?q=alpha%20protocol&scope=global&as_of=2026-10-15",
	})
	if err != nil {
		t.Fatalf("resources/read context as_of: %v", err)
	}
	txt := res.Contents[0].Text
	if !strings.Contains(txt, "lesson.1111aaaa") || strings.Contains(txt, "lesson.2222bbbb") {
		t.Fatalf("unexpected as_of context payload:\n%s", txt)
	}
	if _, err := cs.ReadResource(context.Background(), &mcpsdk.ReadResourceParams{
		URI: "memory://context?q=alpha&as_of=bad-date",
	}); err == nil {
		t.Fatal("invalid as_of must be a resource error")
	}
}

// TestBootstrapPrompt: prompts/list serves memory_bootstrap; prompts/get with
// scope/query arguments renders one user message carrying the pack, the
// instruction and the ids for citation.
func TestBootstrapPrompt(t *testing.T) {
	cs := newSession(t, fixtureHome(t, false))
	list, err := cs.ListPrompts(context.Background(), nil)
	if err != nil {
		t.Fatalf("prompts/list: %v", err)
	}
	found := false
	for _, p := range list.Prompts {
		if p.Name == BootstrapPrompt {
			found = true
		}
	}
	if !found {
		t.Fatalf("prompts/list = %v, want %s", list.Prompts, BootstrapPrompt)
	}

	got, err := cs.GetPrompt(context.Background(), &mcpsdk.GetPromptParams{
		Name:      BootstrapPrompt,
		Arguments: map[string]string{"scope": "global", "query": "alpha bravo charlie"},
	})
	if err != nil {
		t.Fatalf("prompts/get %s: %v", BootstrapPrompt, err)
	}
	if len(got.Messages) != 1 {
		t.Fatalf("messages = %d, want exactly 1", len(got.Messages))
	}
	msg := got.Messages[0]
	if string(msg.Role) != "user" {
		t.Errorf("role = %q, want user", msg.Role)
	}
	msgText := msg.Content.(*mcpsdk.TextContent).Text
	if !strings.Contains(msgText, "authoritative") {
		t.Errorf("message has no one-line instruction:\n%s", msgText)
	}
	if !strings.Contains(msgText, "lesson.bbbb0001") {
		t.Errorf("message does not list the surfaced ids for citation:\n%s", msgText)
	}
}

// frontDates snapshots every record's created/last_used front-matter values —
// the read-only proof for resource reads.
func frontDates(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	recs, err := scanFor(t, root)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		out[r.ID] = fmt.Sprint(r.Front["created"], "|", r.Front["last_used"])
	}
	return out
}

// scanFor lists records via the package's own scan (test-side mirror).
func scanFor(t *testing.T, root string) ([]store.Record, error) {
	t.Helper()
	s := &server{root: root}
	return s.scan()
}

// jsonEqual reports whether two JSON documents are semantically equal.
func jsonEqual(t *testing.T, a, b []byte) bool {
	t.Helper()
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		t.Fatalf("unmarshal %s: %v", a, err)
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		t.Fatalf("unmarshal %s: %v", b, err)
	}
	return reflect.DeepEqual(va, vb)
}

// TestMemoryAddIdempotent (KB P1): adding the same body through memory_add
// twice — the second call must be a non-error result naming the existing
// record, with no second file on disk.
func TestMemoryAddIdempotent(t *testing.T) {
	root := fixtureHome(t, false)
	cs := newSession(t, root)
	countMD := func() int {
		n := 0
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".md") &&
				!strings.Contains(p, "_archive") {
				n++
			}
			return nil
		})
		return n
	}

	text := "**Rule.** MCP idempotency probe body.\n**NOT.** add twice (synthetic fixture — provenance: test-generated, not corpus-derived) (mcp idempotent)"
	first, isErr := callTool(t, cs, "memory_add", map[string]any{
		"text": text, "layer": "lesson", "scope": "global", "title": "mcp idempotency probe",
	})
	if isErr {
		t.Fatalf("first memory_add failed: %s", first)
	}
	id := strings.Split(strings.TrimSpace(first), "\t")[0]
	before := countMD()

	second, isErr := callTool(t, cs, "memory_add", map[string]any{
		"text": text, "layer": "lesson", "scope": "global", "title": "any title at all",
	})
	if isErr {
		t.Fatalf("identical re-add returned an error: %s", second)
	}
	if !strings.HasPrefix(second, "content ซ้ำเป๊ะ (sha256 ") {
		t.Errorf("second add result = %q, want the Thai idempotent message", second)
	}
	if !strings.Contains(second, id) {
		t.Errorf("message must name the existing record %s: %q", id, second)
	}
	if got := countMD(); got != before {
		t.Errorf("identical re-add changed the file count: %d -> %d", before, got)
	}
}

// TestInstructionsSIMRules: the handshake carries the 8 SIM usage rules
// (arXiv:2611.18856 D.2) and names the SIM fields + memory_outcome.
func TestInstructionsSIMRules(t *testing.T) {
	got := instructions("/tmp/not-under-home", "")
	rules := []string{
		"prior experience", // 1
		"provenance",       // 2 (source:/model:/scope:)
		"diagnosis เดิม",   // 3
		"re-assess",        // 4
		"supersede",        // 5
		"revisit",          // 6
		"อธิบายปัญหาใหม่ไม่ได้", // 7
		"task-specific evidence", // 8
	}
	for i, want := range rules {
		if !strings.Contains(got, want) {
			t.Errorf("SIM rule %d missing %q from instructions:\n%s", i+1, want, got)
		}
	}
	for _, want := range []string{"`problem`", "`predicted`", "observed", "`model`", "memory_outcome", "arXiv:2611.18856"} {
		if !strings.Contains(got, want) {
			t.Errorf("instructions missing %q:\n%s", want, got)
		}
	}
}

// TestMemoryOutcomeWired: memory_outcome writes the observed summary, bumps
// last_used, and deliberately leaves uses alone (cite owns that counter).
func TestMemoryOutcomeWired(t *testing.T) {
	root := fixtureHome(t, false)
	cs := newSession(t, root)

	// Cite once so the record has a non-zero uses baseline.
	if _, isErr := callTool(t, cs, "memory_cite", map[string]any{"id": "rule.aaaa0001"}); isErr {
		t.Fatal("cite failed")
	}

	text, isErr := callTool(t, cs, "memory_outcome", map[string]any{
		"id": "rule.aaaa0001", "fixed": "flake หาย", "missed": "p99 ยังช้า",
	})
	if isErr {
		t.Fatalf("memory_outcome returned an error: %s", text)
	}
	if !strings.HasPrefix(text, "rule.aaaa0001\t") || !strings.Contains(text, "fixed: flake หาย") {
		t.Fatalf("memory_outcome output = %q, want id + observed summary", text)
	}

	data, err := os.ReadFile(filepath.Join(root, "rules", "always-verify-on-disk-rule.aaaa0001.md"))
	if err != nil {
		t.Fatal(err)
	}
	fileText := string(data)
	for _, want := range []string{
		`observed: "fixed: flake หาย; missed: p99 ยังช้า"`,
		"uses: 1", // unchanged by outcome
	} {
		if !strings.Contains(fileText, want) {
			t.Errorf("record file missing %q:\n%s", want, fileText)
		}
	}

	log, err := os.ReadFile(filepath.Join(root, "ops", "recall-log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), `"type":"outcome"`) {
		t.Errorf("recall log has no outcome row:\n%s", log)
	}

	// Negative: no outcome part is a loud refusal, not a silent no-op.
	if _, isErr := callTool(t, cs, "memory_outcome", map[string]any{"id": "rule.aaaa0001"}); !isErr {
		t.Error("memory_outcome without fixed/missed/note must fail")
	}
}

func TestV06OptionalFrozenParams(t *testing.T) {
	root := fixtureHome(t, false)
	vaultDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(vaultDir, "arch-notes.md"), []byte("# Cache Strategy\nUse write-through cache for external vault queries.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ext.AddVault(root, "notes", vaultDir); err != nil {
		t.Fatal(err)
	}
	if _, err := ext.Reindex(root, "notes"); err != nil {
		t.Fatal(err)
	}

	cs := newSession(t, root)

	// 1. memory_add with SIM + temporal + auto_link fields.
	body1 := "**Rule.** Use write-through cache for external vault queries.\n**NOT.** bypass cache on cold start.\n**Evidence.** bench-1\n"
	out1, isErr := callTool(t, cs, "memory_add", map[string]any{
		"text": body1, "layer": "lesson", "scope": "global", "title": "cache-one",
		"problem": "cold-start-latency", "predicted": "p99 drops below 50ms", "model": "gemini",
		"valid_from": "2026-01-01", "valid_to": "2026-12-31",
	})
	if isErr {
		t.Fatalf("memory_add 1 failed: %s", out1)
	}
	id1 := strings.Split(strings.TrimSpace(out1), "\t")[0]
	rel1 := strings.Split(strings.TrimSpace(out1), "\t")[1]
	raw1, err := os.ReadFile(filepath.Join(root, rel1))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"problem: cold-start-latency", "predicted: p99 drops below 50ms", "model: gemini", "valid_from: 2026-01-01", "valid_to: 2026-12-31"} {
		if !strings.Contains(string(raw1), want) {
			t.Errorf("record missing %q:\n%s", want, raw1)
		}
	}

	// Second similar record with auto_link=true should link to id1.
	body2 := "**Rule.** Use write-through cache for external vault queries and warm index.\n**NOT.** skip warm index.\n**Evidence.** bench-2\n"
	out2, isErr := callTool(t, cs, "memory_add", map[string]any{
		"text": body2, "layer": "lesson", "scope": "global", "title": "cache-two", "auto_link": true,
	})
	if isErr {
		t.Fatalf("memory_add 2 failed: %s", out2)
	}
	if !strings.Contains(out2, "related="+id1) {
		t.Errorf("memory_add auto_link output = %q, want related=%s", out2, id1)
	}

	// 2. memory_search with as_of (valid vs out-of-window vs invalid date).
	sHit, isErr := callTool(t, cs, "memory_search", map[string]any{"query": "write-through cache", "as_of": "2026-06-01"})
	if isErr || !strings.Contains(sHit, id1) {
		t.Errorf("search as_of in-window failed (%v): %s", isErr, sHit)
	}
	sMiss, isErr := callTool(t, cs, "memory_search", map[string]any{"query": "write-through cache", "as_of": "2027-06-01"})
	if isErr || strings.Contains(sMiss, id1) {
		t.Errorf("search as_of out-of-window should exclude %s (%v): %s", id1, isErr, sMiss)
	}
	if _, isErr := callTool(t, cs, "memory_search", map[string]any{"query": "cache", "as_of": "2026-99-99"}); !isErr {
		t.Error("search with invalid as_of must error")
	}

	// 3. memory_context with as_of and with_external.
	ctxOut, isErr := callTool(t, cs, "memory_context", map[string]any{
		"scope": "global", "query": "cache", "as_of": "2026-06-01", "with_external": true, "no_touch": true,
	})
	if isErr {
		t.Fatalf("memory_context with_external failed: %s", ctxOut)
	}
	if !strings.Contains(ctxOut, "External vault") && !strings.Contains(ctxOut, "arch-notes.md") {
		t.Errorf("memory_context with_external missing vault pointer:\n%s", ctxOut)
	}
}

func TestV06AdditiveTools(t *testing.T) {
	root := fixtureHome(t, false)
	vaultDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(vaultDir, "guide.md"), []byte("# Retry Guide\nUse exponential backoff with jitter.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ext.AddVault(root, "docs", vaultDir); err != nil {
		t.Fatal(err)
	}
	if _, err := ext.Reindex(root, "docs"); err != nil {
		t.Fatal(err)
	}

	cs := newSession(t, root)

	// memory_links: text + json + error cases
	lText, isErr := callTool(t, cs, "memory_links", map[string]any{"id": "rule.aaaa0001", "related": true, "mentions": true})
	if isErr || !strings.Contains(lText, "record  rule.aaaa0001") {
		t.Fatalf("memory_links text failed (%v): %s", isErr, lText)
	}
	lJSON, isErr := callTool(t, cs, "memory_links", map[string]any{"id": "rule.aaaa0001", "json": true})
	if isErr {
		t.Fatalf("memory_links json failed: %s", lJSON)
	}
	var lParsed map[string]any
	if err := json.Unmarshal([]byte(lJSON), &lParsed); err != nil {
		t.Fatalf("memory_links invalid JSON: %v\n%s", err, lJSON)
	}
	if _, isErr := callTool(t, cs, "memory_links", map[string]any{"id": "lesson.deadbeef"}); !isErr {
		t.Error("memory_links on unknown id must fail")
	}

	// memory_supersede: add new record then supersede lesson.bbbb0001
	newOut, isErr := callTool(t, cs, "memory_add", map[string]any{
		"text": "**Rule.** Replacement rule.\n**NOT.** old.\n**Evidence.** test",
		"layer": "lesson", "scope": "global", "title": "replacement",
	})
	if isErr {
		t.Fatalf("memory_add failed: %s", newOut)
	}
	newID := strings.Split(strings.TrimSpace(newOut), "\t")[0]
	supOut, isErr := callTool(t, cs, "memory_supersede", map[string]any{"old_id": "lesson.bbbb0001", "with_id": newID})
	if isErr || !strings.Contains(supOut, "superseded by "+newID) {
		t.Fatalf("memory_supersede failed (%v): %s", isErr, supOut)
	}
	if _, isErr := callTool(t, cs, "memory_supersede", map[string]any{"old_id": "lesson.deadbeef", "with_id": newID}); !isErr {
		t.Error("memory_supersede on unknown old_id must fail")
	}

	// memory_review: stale=true (text + json) + quarantine exit
	revStale, isErr := callTool(t, cs, "memory_review", map[string]any{"stale": true, "days": 0, "json": true})
	if isErr {
		t.Fatalf("memory_review stale json failed: %s", revStale)
	}
	var staleRows []map[string]any
	if err := json.Unmarshal([]byte(revStale), &staleRows); err != nil {
		t.Fatalf("memory_review stale invalid JSON: %v\n%s", err, revStale)
	}
	qOut, isErr := callTool(t, cs, "memory_add", map[string]any{
		"text": "**Rule.** Quarantined note.\n**NOT.** unreviewed.\n**Evidence.** test",
		"layer": "lesson", "scope": "global", "sensitivity": "quarantine", "title": "quar-test",
	})
	if isErr {
		t.Fatalf("memory_add quarantine failed: %s", qOut)
	}
	qID := strings.Split(strings.TrimSpace(qOut), "\t")[0]
	revOK, isErr := callTool(t, cs, "memory_review", map[string]any{"id": qID, "evidence": []string{"reviewed: safe"}})
	if isErr || !strings.Contains(revOK, "reviewed") {
		t.Fatalf("memory_review quarantine exit failed (%v): %s", isErr, revOK)
	}
	if _, isErr := callTool(t, cs, "memory_review", map[string]any{"id": qID}); !isErr {
		t.Error("memory_review without evidence must fail")
	}

	// memory_maintain: omitted dry_run defaults to dry-run (json=true)
	mOut, isErr := callTool(t, cs, "memory_maintain", map[string]any{"json": true})
	if isErr {
		t.Fatalf("memory_maintain dry-run failed: %s", mOut)
	}
	var mRep map[string]any
	if err := json.Unmarshal([]byte(mOut), &mRep); err != nil {
		t.Fatalf("memory_maintain invalid JSON: %v\n%s", err, mOut)
	}
	if dry, _ := mRep["dry_run"].(bool); !dry {
		t.Errorf("memory_maintain omitted dry_run should default to true, got %v", mRep["dry_run"])
	}
	mApply, isErr := callTool(t, cs, "memory_maintain", map[string]any{"dry_run": false})
	if isErr || !strings.Contains(mApply, "maintain (apply)") {
		t.Fatalf("memory_maintain apply failed (%v): %s", isErr, mApply)
	}

	// memory_ext_search: hit + filter + empty query error
	extOut, isErr := callTool(t, cs, "memory_ext_search", map[string]any{"query": "exponential backoff", "vault": "docs", "json": true})
	if isErr || !strings.Contains(extOut, "guide.md") {
		t.Fatalf("memory_ext_search failed (%v): %s", isErr, extOut)
	}
	if _, isErr := callTool(t, cs, "memory_ext_search", map[string]any{"query": "   "}); !isErr {
		t.Error("memory_ext_search with blank query must fail")
	}
}
