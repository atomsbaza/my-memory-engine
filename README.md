# my-memory-engine

A local-first, cross-harness **agent memory engine** written in Go. Markdown records in a git repo are the source of truth; everything else (SQLite FTS5 index, vector/embedding tables, cache) is derived and rebuildable.

```
License: MIT (see LICENSE) · Language: Go 1.27 · Module: github.com/atomsbaza/my-memory-engine
```

## Install

### macOS / Linux / WSL2

```sh
curl -fsSL https://raw.githubusercontent.com/atomsbaza/my-memory-engine/main/install.sh | sh
```

With one-step store init and harness registration (`claude`, `codex`, `gemini`, `opencode`, `cursor`, `hermes`, `omp`, `kiro`, `qoder`):

```sh
curl -fsSL https://raw.githubusercontent.com/atomsbaza/my-memory-engine/main/install.sh | sh -s -- --with-init --install-harnesses
```

> **WSL2 tip:** Keep `~/my-memory` on the Linux filesystem (not `/mnt/c`) so SQLite WAL, `flock`, and git stay fast.

### Windows (PowerShell)

```powershell
irm https://raw.githubusercontent.com/atomsbaza/my-memory-engine/main/install.ps1 | iex
```

Then initialize your store and wire harnesses:

```powershell
mem init
mem-install --all --yes
mem-install --schedule --yes --git-hooks --yes
```

## Features

| Area | What you get |
|---|---|
| **Record store** | Markdown + YAML frontmatter, one file per fact, in a git working tree. Layers: `rule`, `project`, `lesson`, `decision`, `handoff`, `knowledge` plus append-only `ops/`. |
| **Hybrid & graph retrieval** | SQLite FTS5 (BM25) + TF-IDF sparse vectors + optional dense embeddings + **HippoRAG-lite PPR** multi-hop graph stream, fused with Reciprocal Rank Fusion (`k=60`), plus built-in Thai dictionary word segmentation. |
| **Point-in-time (`--as-of`)** | Bi-temporal filtering (`[valid_from, valid_to)` + `superseded_by` fallback) via `mem search --as-of YYYY-MM-DD`, `mem context --as-of`, and MCP `memory://context{?q,scope,budget,as_of}`. |
| **Zettelkasten auto-linking** | Zero-LLM Jaccard band (`0.40–0.87`, cap 3) via `mem add --auto-link` and `mem maintain` to populate `related` edges for `mem links`, `mem graph`, and PPR traversal. |
| **External vaults** | Read-only external markdown vault indexing (`mem ext add/list/rm/reindex/search`), `mem context --with-external`, `mem verify --check-external`, and MCP `memory://external`. |
| **Export & Import** | `mem export` (`jsonl`, `.tar.gz` `bundle` + SHA256 `manifest.json`, `md`; skips `private`/`quarantine` by default) and `mem import jsonl\|bundle` (dry-run default, `store.GuardWith`, `--on-conflict skip\|overwrite\|supersede`). |
| **Lifecycle governance** | `archive`, `promote`, `compact`, `maintain`, `supersede`, `cite`, `outcome` (SIM predicted vs observed). |
| **Write guards** | Secret scan, absolute-path refusal, PII regex, prompt-injection warnings, near-duplicate block/warn, atomicity limits, and idempotent `content_sha256` ingest. |
| **Hooks & MCP** | `session-start` / `user-prompt` / `stop` hooks + stdio MCP server (`13` frozen tools + `6` additive tools: `memory_outcome`, `memory_links`, `memory_supersede`, `memory_review`, `memory_maintain`, `memory_ext_search` + read-only Resources + `memory_bootstrap` prompt). |
| **Local web UI** | `mem ui`: review inbox (expired / over-injected / never injected), browse, keep/cite/archive/supersede/re-scope with undo, and a Recall Inspector showing what the prompt hook picks and why. Loopback only, one-time link, private records hidden until revealed. |
| **Sync & Eval** | Opt-in `mem sync` via git CLI, plus `mem eval` golden corpus gate (`recall@5`, `MRR`, abstention, `kind:"update"`, `kind:"temporal"`). |

## Build

```sh
go build -o bin/mem ./cmd/mem                  # engine
go build -o bin/mem-install ./cmd/mem-install  # harness installer
go test ./...                                  # full test suite

./bin/mem --version                            # mem version 0.6.0
```

Current release: **v0.6.0** (see [CHANGELOG.md](CHANGELOG.md) and git tags). No runtime dependencies beyond `git` (used only for commits and explicit `mem sync`).

## Usage

```sh
export MEM_HOME=~/my-memory                    # optional (defaults to ~/my-memory)

mem context                                    # rules + scoped records + knowledge pointers
mem context --as-of 2026-11-15                 # point-in-time context snapshot
mem search "fts5 ranking" --limit 5
mem search "auth flow" --as-of 2026-11-15
mem links lesson.1a2b0001                      # supersede, evidence, related, body refs
mem ui                                         # local web inspector/curator (127.0.0.1 only)
mem graph                                      # offline HTML viewer (./mem-graph.html)
mem trace "security guard"                     # RRF breakdown + layer allocation
mem add --layer lesson --scope global --auto-link --file - --title "..." < note.md
mem maintain --dry-run                         # verify + compact + archive + auto-link
mem ext add obsidian ~/Obsidian\ Vault && mem ext reindex
mem export --format bundle -o backup.tar.gz
mem import bundle --path backup.tar.gz --apply --on-conflict supersede
mem verify --check-external                    # schema/secret/path/dup/index + external pointers
mem upgrade --check                            # check GitHub Releases (verifies SHA-256 on upgrade)
mem stats
```

See [`docs/advanced-usage.md`](docs/advanced-usage.md) for MCP surfaces, SIM rules, staleness/mentions, idempotent ingest, and lifecycle details, and [`docs/cli-commands.md`](docs/cli-commands.md) for the full 33-command reference.

## Architecture

Single modular-monolith binary; CLI, MCP, and hook entrypoints all share the same `domain` layer. Markdown in the data repo is canonical; `.memory/` (SQLite index) is derived and rebuildable. Network access exists only in `mem sync`, `mem embed` (loopback `ollama` / `openai-local`), `mem upgrade`, and `install.sh`/`install.ps1`; `mem ui` listens on `127.0.0.1` only and sends nothing off the machine.

```
harness (claude, omp, …)
   │  MCP stdio · hooks · CLI
   ▼
engine core ── domain / codec / schema / store / index / sync
   │                    │
   ▼                    ▼
canonical git tree   derived index (.memory/, gitignored)
   └── opt-in: git remote (any host, never force-pushed)
```

## Data boundary

- This repo contains synthetic fixtures only (`testdata/`), enforced by `tools/hygiene-gate.sh` and gitleaks.
- Personal records, prompt logs, and real-corpus eval artifacts live in your private memory repo (`~/my-memory`).

## Semantic search (optional)

Embeddings are **off by default**. To enable local semantic search via Ollama (`http://127.0.0.1:11434`) or a loopback OpenAI-compatible server (`openai-local`, e.g. LM Studio / `llama-server` at `http://127.0.0.1:1234/v1`). Any other address is refused, including one that a synced `taxonomy.json` brings in:

```sh
ollama pull nomic-embed-text
mem embed set ollama && mem reindex
# or: mem embed set openai-local --model nomic-embed-text && mem reindex
```

To manage AGE encryption keys for `sensitivity: private` records:

```sh
mem key init && mem key status
```

Private records (marked so, or holding an AGE body) are never injected by the prompt hooks or written by `mem render`. An agent still gets them by asking: `mem search`, `mem show`, `mem context` and the MCP tools return them.

Revert embeddings anytime with `mem embed set off && mem reindex`.

## Docs

- [`CHANGELOG.md`](CHANGELOG.md) — release notes and version history
- [`docs/cli-commands.md`](docs/cli-commands.md) — 33-command CLI reference
- [`docs/advanced-usage.md`](docs/advanced-usage.md) — MCP surfaces, SIM rules, lifecycle, and internals
- [`docs/spec/design.md`](docs/spec/design.md) — architecture design spec
