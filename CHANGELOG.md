# Changelog

All notable changes to `my-memory-engine` are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.7.0] - 2026-12-23

### Added

- **`mem ui`** (33rd CLI command): a local web inspector and curator on `127.0.0.1`. Inbox of records worth reviewing, Browse, record detail with git history, keep / cite / archive / supersede / change scope with undo, and a Recall Inspector that runs the hook's own selection. The link carries a single-use 60-second code (press Enter for a new one); private records stay hidden until revealed and quarantined ones are never shown. No new module dependency.
- Recall log statistics, review flags and score parts behind the UI.

### Changed

- The `user-prompt` hook's selection is now one function shared with the Recall Inspector; apart from the private-record rule below, the hook behaves as before.
- `mem init` ignores `ops/recall-log.jsonl`, which holds prompt excerpts.
- **Private records are no longer injected** by the `session-start` and `user-prompt` hooks, nor written into agent files by `mem render`. This covers `sensitivity: private`, an unknown marking and an AGE body. `mem search`, `mem show`, `mem context` and the MCP tools still return them.
- **Owner-only files.** What the engine creates in a memory home is now `0600` (directories `0700`), and rewriting a file keeps its mode instead of forcing `0644`. This also holds for agent configs edited by `mem-install`. Files that exist already, or that git creates, keep their modes: `mem doctor` notes a home other users can open and suggests `chmod 700`.
- **Symlinks are not records.** A symlink or a pipe in a layer directory, and a layer directory that leads outside the home, is reported by `mem verify` and `mem doctor` instead of being read. `mem promote --scan` skips a linked `ops/failures` and says so. A synced store can no longer pull another file of the machine into search results or prompts.
- The `ollama` embedder accepts loopback addresses only, like `openai-local`, and neither follows redirects. A remote `base_url` that worked before now fails with an error; the hook then recalls without embeddings.
- Restart long-running agents and MCP servers after upgrading; a running process keeps the old behaviour.

### Fixed

- Concurrent writes: touch and supersede re-read records under the store lock, so they no longer revert a newer change.
- Rewriting a record (`mem cite`, `outcome`, `review`, `supersede`, `archive`, `import`) no longer splits list items that contain commas, or merges items after a lone quote. A title in square brackets stays a title.
- Front matter that ends with a block list or an empty field is read instead of being ignored.
- Day counts follow the local calendar in every timezone: a record no longer expires a day early west of UTC, `mem stale` and the ages in `mem ui` are no longer a day short east of it, and a clock change does not shift the recency score.
- The `user-prompt` hook no longer crashes when the embedding model does not match the index; it recalls without the dense stream.
- CI: `tools/hygiene-gate.sh --self-test` works with GNU `mktemp` and stops if it cannot create a temporary directory, and two tests no longer assume Unix behaviour on Windows.

## [0.6.0] - 2026-12-05

### Added

- **MCP Surface Parity (19 tools: 13 frozen + 6 additive):**
  - Added 5 additive MCP tools (`memory_links`, `memory_supersede`, `memory_review`, `memory_maintain`, `memory_ext_search`) in `internal/mcp/tools.additive.json` while keeping `internal/mcp/tools.frozen.json` unchanged (`0` diff).
  - Extended frozen MCP tools with backward-compatible optional parameters (`pack`, `as_of`, `with_external`, `problem`, `predicted`, `observed`, `model`, `valid_from`, `valid_to`, `contradicts`, `auto_link`).
  - Extracted shared graph-link logic into `internal/domain/links.go` for CLI and MCP reuse.
- **Zero-Python Operations (`mem-install` & `mem upgrade`):**
  - Added `mem-install --schedule` (dry-run by default; `--yes` to apply) for periodic `mem maintain` and `mem export --format bundle` via macOS LaunchAgent, Linux systemd user timers, or Windows Task Scheduler.
  - Added `mem-install --git-hooks` to install `pre-commit` (`mem verify`) and `pre-push` (`mem verify` + `gitleaks`) hooks into the memory data repository, plus `--mem-home`, `--backup-dir`, and `--yes` confirmation gating.
  - Added `mem upgrade [--check] [--version vX.Y.Z] [--dir DIR]` (32nd CLI command) with GitHub Releases SHA-256 checksum verification against `checksums.txt`, host-scoped auth token handling, path-traversal protection, size-bounded extraction, and atomic binary replacement.
- **Loopback OpenAI-Compatible Embedder (`openai-local`):** Added `openai-local` provider in `internal/embed` with loopback-only URL validation (`127.0.0.1` / `localhost`, preserving `NFR-NET-01`) for LM Studio, `llama-server`, and vLLM.
- **AGE Private-Key UX:** Added `mem key init` and `mem key status` (31st CLI command, `0600` key file permissions, no secret output on stdout) and a private-record decrypt probe in `mem doctor`.
- **CI Quality Gates & Roadmap:** Added `docs/roadmap-v0.6.md` and hardened `.github/workflows/ci.yml` with synthetic golden eval (`go test ./internal/eval -v -count=1`), `tools/hygiene-gate.sh` + `--self-test`, and `goreleaser check`.

### Changed

- **Incremental Graph Edge Cache (`SchemaVersion = 4`):** Added `rec_edges` and `idx_rec_edges_src` in `internal/index` so HippoRAG-lite PPR reads precomputed edges through the single SQLite connection instead of rescanning markdown records per query.
- **Stats & Source Hygiene:** Normalized and validated `source` whitespace on write and in `mem verify`; added `kiro` and `qoder` harness rows to `mem stats` when writes > 0.
- **Documentation:** Synced `docs/cli-commands.md` (32 commands), `docs/advanced-usage.md`, `README.md`, and `AGENTS.md`.

## [0.5.1] - 2026-12-02

- Added `mem export` (`jsonl`, `.tar.gz` `bundle` with SHA-256 `manifest.json`, `md`) and extended `mem import jsonl|bundle`.
- Streamlined `README.md` and moved advanced reference material to `docs/advanced-usage.md`.

## [0.5.0] - 2026-12-02

- Added cross-platform installers (`install.sh` for macOS/Linux/WSL2, `install.ps1` for Windows PowerShell) and GoReleaser release pipeline.

## [0.4.0] - 2026-12-02

- Added Self-Evolving Zettelkasten zero-LLM auto-linking (`mem add --auto-link`, `mem maintain`, `mem links`, `mem graph` `related` edges).

## [0.3.0] - 2026-12-02

- Added bi-temporal point-in-time retrieval (`--as-of`) and HippoRAG-lite Personalized PageRank (PPR) multi-hop graph retrieval.

## [0.2.1] - 2026-11-27

- Polished external vault support (`--with-external`, `--check-external`).

## [0.2.0] - 2026-11-27

- Added Thai dictionary tokenizer, external vault index, incremental sync, bi-temporal edges, `mem maintain`, knapsack packing, `age` encryption, MCP elicitation, and Qoder hooks.

## [0.1.0] - 2026-11-08

- Initial Go modular-monolith engine release: 20 CLI commands + `--version`, 13 frozen MCP tools, 7 harness hooks, and hybrid RRF retrieval.
