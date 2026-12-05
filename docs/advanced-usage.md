# Advanced Usage & Internals

Detailed reference for `my-memory-engine` surfaces, lifecycle commands, and internals.

## MCP surfaces (tools vs resources vs prompts)

The server exposes three protocol surfaces, separated by who controls the call:

- **Tools (writes + agent-driven calls, frozen + additive):** the 13 frozen `memory_*` tools (`internal/mcp/tools.frozen.json`) plus 6 additive tools from `internal/mcp/tools.additive.json` (`memory_outcome`, `memory_links`, `memory_supersede`, `memory_review`, `memory_maintain`, `memory_ext_search`). `memory_add` accepts optional SIM/temporal/graph fields (`problem`, `predicted`, `observed`, `model`, `valid_from`, `valid_to`, `contradicts`, `auto_link`) and inherits the domain write guards, including atomicity limits and the knowledge-needs-a-tag rule. `memory_search` and `memory_context` accept `as_of` (`YYYY-MM-DD`), and `memory_context` accepts `pack` and `with_external`.
- **Resources (host-controlled reads):** strictly read-only (`no_touch` semantics):
  - `memory://rules` — active rules as markdown (`id + title + body`, sorted by rel path).
  - `memory://stats` — `memory_stats` payload as JSON text.
  - `memory://record/{id}` — one record in full (`exact id` or unique prefix like `mem show`).
  - `memory://context{?q,scope,budget,as_of}` — budgeted context pack (`RenderContext`) with a `provenance:` header listing included ids. Budget defaults to `20000` chars (`500..20000`), `as_of` filters `YYYY-MM-DD`.
  - `memory://external{?q,vault,limit}` — read-only search over external markdown vaults registered in `.memory/external.json`.
- **Prompts (user-picked entry points):** `memory_bootstrap` (`scope`, `query`, both optional) renders one user message carrying the context pack and ids to cite.

All three lists are static (no `listChanged` notifications) and stdout stays pure newline-delimited JSON-RPC.

## SIM alignment — predicted vs observed, provenance, 8 usage rules

Adapted from *Self-Improvement Memory* (SIM/CRSI, Google Cloud AI + DeepMind, arXiv:2611.18856):

| field | written when | cap | meaning |
|---|---|---|---|
| `problem` | add | 80 | root-cause/grouping key for a recurring problem |
| `predicted` | add | 200 | what this record predicts will improve — recorded BEFORE verification |
| `observed` | `mem outcome` | 200 | measured outcome after use: `fixed: …; missed: …; note: …` |
| `model` | add | 40 | policy model / harness validated on (e.g. `claude`, `gemini`, `omp`) |

- `mem outcome <id> [--fixed T] [--missed T] [--note T]` writes `observed`, bumps `last_used`, and commits without touching `uses` (`mem cite` owns `uses`). MCP tool: `memory_outcome`.
- `mem verify` warns when a lesson carries `predicted` without `observed` after `uses >= 3`.

**The 8 SIM usage rules:**
1. Treat every record as prior experience, not an order.
2. Check provenance (`source:` / `model:` / `scope:`) before reuse.
3. Start from the old diagnosis when it explains the current problem.
4. Reuse rationale, but re-assess the fix whenever context/benchmark changed.
5. Revise/replace (`supersede`) when new evidence warrants it.
6. Revisit a previously tried path only with new evidence.
7. Create a new record (new `problem` key) when the old diagnosis no longer explains.
8. Weight task-specific evidence higher when the setting is close, lower when context/model differ.

## Staleness report (`review --stale`)

`mem review --stale [--days N] [--limit N] [--json]` lists active records whose `last_used` (fallback `created`) is at least `--days` (default `90`) days old, sorted days-desc (read-only; no touch, no git).

## Mention edges (`--mentions`, off by default)

`mem links <id> --mentions` and `mem graph --mentions` include bare prose record IDs as dotted `mention` edges (excluding self-references and `[id: ...]` markers).

## Idempotent ingest (`content_sha256`)

Every written record carries `content_sha256` over its normalized body (NFC, LF, trimmed trailing spaces). Re-adding identical content in the same `layer + scope` exits `0` naming the existing record; different `layer/scope` writes with a warning.

## Visualising connections (`links` / `graph`)

- `mem links <id> [--depth N] [--related] [--mentions] [--json]` inspects outbound/inbound edges (`supersedes`, `evidence`, `related`, `body-ref`).
- `mem graph [--format html|json] [-o FILE] [--scope S] [--layer L] [--related] [--mentions]` exports a self-contained offline HTML viewer or JSON graph. Never commit generated `mem-graph.*` files containing private corpus metadata.

## Lifecycle (`archive` / `promote` / `compact` / `maintain`)

- `mem archive [--threshold F] [--dry-run]` — moves active records below retention threshold (default `0.15`) to `_archive/<layer>/`.
- `mem promote [--min-uses N] [--force] [--dry-run] [--scan]` — promotes proven lessons to rules or writes `ops/promotions-candidates.md`.
- `mem compact [--days N] [--min-group N] [--dry-run]` — folds old handoffs into one `knowledge` record per scope.
- `mem maintain [--dry-run] [--json]` — runs `verify` + `compact` + `archive` + `promote` scan + `AutoLink` + `reindex`.
- `mem key init|status` — generates a `0600` X25519 AGE keypair (`.memory/age.key`) and checks `MEM_AGE_RECIPIENT`/`MEM_AGE_KEY_FILE` decryption health (also probed by `mem doctor`).
- `mem upgrade [--check] [--version vX.Y.Z] [--dir DIR]` — checks GitHub Releases and atomically replaces `mem`/`mem-install` after SHA-256 verification against `checksums.txt`.
- `mem-install --schedule --yes` / `--git-hooks --yes` — installs daily `mem maintain` + bundle backup schedules (launchd / systemd user timer / Windows Task Scheduler) and `pre-commit`/`pre-push` verification hooks into `--mem-home`.
