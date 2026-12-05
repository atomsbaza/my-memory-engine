# v0.6.0 Roadmap — Agent-First Parity & Zero-Python Operations

Baseline: `v0.5.1` (`github.com/atomsbaza/my-memory-engine`).
Status: Completed in `v0.6.0` (see `CHANGELOG.md`).

```mermaid
flowchart LR
  T4["T4: CI Gates & Docs Sync"] --> T1["T1: MCP Surface Parity"] --> T3["T3: Scale, Local Embed & Hygiene"] --> T2["T2: Zero-Python Ops"]
```

## Track 4 (`T4`): CI Gates, Docs Sync & Repo Housekeeping

**Deliverables:**
- Publish this roadmap (`docs/roadmap-v0.6.md`).
- Harden `.github/workflows/ci.yml` with synthetic golden eval (`go test ./internal/eval -v -count=1`), `hygiene-gate.sh` + `--self-test`, and `goreleaser check`.
- Sync `internal/cli/cli.go` command synopses and comments with shipped flags and regenerate `docs/cli-commands.md`.
- Update `AGENTS.md` to reflect the current Go modular-monolith baseline (`v0.5.1`).

**Exit gate:** `go vet ./...`, `go test -short ./... -count=1`, `go test ./internal/eval -v -count=1`, `go test ./tests/perf -v -count=1`, `bash tools/hygiene-gate.sh` (+ `--self-test`), and `goreleaser check` all pass.

## Track 1 (`T1`): MCP Surface Parity

**Deliverables:**
- Keep the 13 frozen MCP tools (`internal/mcp/tools.frozen.json`) non-breaking and add additive tools in `internal/mcp/tools.additive.json`:
  - `memory_links`, `memory_supersede`, `memory_review`, `memory_maintain`, `memory_ext_search`.
- Extend optional backward-compatible input fields on `memory_add` (`problem`, `predicted`, `model`, `valid_from`, `valid_to`, `auto_link`) and on `memory_search` / `memory_context` (`as_of`, `with_external`).
- Update `internal/mcp/mcp_test.go` and `tests/mcp/contract_test.go` to pin the expanded schema and tool order.

**Exit gate:** MCP contract tests, unit tests, and CLI/MCP parity checks pass with zero breaking changes to the 13 frozen tools.

## Track 3 (`T3`): Scale, Local Embedder & Hygiene

**Deliverables:**
- **Incremental edge table (`rec_edges`, `SchemaVersion=4`):** maintain graph edges during `index.Sync` so `ppr.go` reads precomputed edges instead of scanning and regex-parsing every record per query.
- **OpenAI-compatible local embedder (`openai-local`):** add loopback-only (`127.0.0.1` / `localhost`) embedding provider support in `internal/embed` for LM Studio, `llama-server`, and vLLM while preserving `NFR-NET-01`.
- **AGE key UX (`internal/priv`):** add `mem doctor` decrypt-probe for `sensitivity=private` records and key management helpers (`mem key init` / `mem key status`).
- **Stats & source hygiene:** include `kiro` and `qoder` in `mem stats` harness coverage; trim/validate `source` on write and warn on malformed `source` values in `mem verify`.

**Exit gate:** `go test -short ./...`, `tests/perf` G6 hook latency (`p50 <= 150 ms`), and `mem verify` / `mem doctor` integration tests pass.

## Track 2 (`T2`): Zero-Python Operations

**Deliverables:**
- `mem-install --schedule` (dry-run default, `--yes` to apply): install periodic `mem maintain` + `mem export --format bundle` schedules via macOS LaunchAgent, Linux systemd user timers, or Windows Task Scheduler.
- `mem-install --git-hooks`: install `pre-commit` (`mem verify`) and `pre-push` (`gitleaks`) hooks into the memory data repo.
- `mem upgrade [--check]`: check the latest GitHub release and upgrade binaries with SHA-256 checksum verification.

**Exit gate:** Installer dry-run/apply tests, git-hook probes, and `go test -short ./...` pass across supported platforms.

## Out of Scope (Deferred to v0.7.0+)

- **`mem ui` (Local Web Inspector / TUI):** separate milestone (`mem graph` offline HTML viewer covers visualization in the meantime).
- **LLM-assisted consolidation / auto-promotion:** deferred until sufficient `SIM outcome` (`predicted` vs `observed`) telemetry is collected.
- **Multi-user / team sync server:** out of scope; the engine remains local-first markdown + git.
