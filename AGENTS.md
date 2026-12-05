# AGENTS.md

Repository guide for `github.com/atomsbaza/my-memory-engine` (public Go 1.27 modular monolith, baseline `v0.6.0`).

- **Data boundary:** `testdata/` contains synthetic fixtures only; real corpus records, prompt logs, and private eval artifacts live in `~/my-memory` only. Never commit personal identifiers or absolute home paths (`bash tools/hygiene-gate.sh` must exit 0).
- **CLI & MCP surface sync:** Any new CLI command or MCP tool/resource must update `internal/cli/cli.go`, `internal/cli/manifest.go`, `docs/cli-commands.md`, `internal/cli/cli_test.go`, `internal/mcp/mcp_test.go`, and `tests/mcp/contract_test.go` together.
- **Testing rule:** Every new CLI flag or subcommand requires an integration test in `internal/cli/*_test.go` (do not rely solely on `internal/domain` or `internal/ext` unit tests).
- **Git discipline:** Use an isolated feature branch and worktree per track. No AI attribution in commit messages, no secrets, and never push, tag, or open a PR without explicit owner confirmation.
- **Verification before done:** Run `go test -short ./... -count=1`, `go test ./tests/perf -v -count=1`, `bash tools/hygiene-gate.sh`, and `goreleaser check` before claiming completion.
