# `mem ui` — local web inspector and curator

Status: reviewed 2026-12-23 (GO WITH CHANGES; the changes are folded in). Phase 1 released in v0.7.0; phase 2 is planned.

Delivery is in two phases. **Phase 1:** Inbox, Browse, Record detail, Recall Inspector, store name and sync *status*. **Phase 2:** the Import / Export screen and the Sync button (sections marked P2). Phase 1 ships no dead navigation: P2 controls are absent until P2 lands.

## 1. Problem and goal

Records are injected into agent prompts automatically, but almost nothing records whether they helped. `mem ui` must

1. show what an agent actually received for a prompt, and why;
2. make removing or fixing a bad record a one-key decision.

It is not a general editor, and it does not replace the CLI.

## 2. Facts from the engine that constrain the design

- F1. The user-prompt hook passes an empty scope. With an empty scope `SelectFrom` applies no scope filter, so **moving a record from `global` to `project:x` does not reduce how often the hook injects it.** The UI must not promise that it does.
- F2. `rule` records are injected at every session start by design. They are never "over-injected".
- F3. User-prompt recall only draws from `lesson`, `decision`, `handoff`. `project` and `knowledge` records cannot appear there, so "never injected" is meaningless for them.
- F4. `uses` / `cite` is nearly unused. Never infer "useless" from a missing cite.
- F5. `store.Scan` skips `_archive/`. Archived records are not listed.
- F6. A home may have no git remote (for example a work machine). That is a normal state, not an error.
- F7. Record ids are stable identifiers. Changing a scope keeps the id.
- F8. `ops/recall-log.jsonl` is append-only and contains prompt excerpts. It must stay local, but `mem init` does not ignore it today, so on a fresh home the Stop hook commits it. Phase 1 fixes this.
- F9. The hook logs a row only when it picked something. Rows are therefore *recalls*, not all prompts.
- F10. Hooks, MCP servers and the UI write concurrently. The Stop hook commits everything with `git add -A`, without the store lock.

## 3. Architecture

```mermaid
flowchart LR
  B["Browser"] -->|"127.0.0.1 + bearer token"| S["internal/ui<br/>HTTP + JSON"]
  S --> D["internal/domain<br/>curate, transfer"]
  S --> R["internal/recall<br/>log statistics, flags"]
  S -->|"injected func"| P["cli recall path<br/>shared with the hook"]
  D --> M["markdown + git"]
  R -->|"read only"| L["ops/recall-log.jsonl"]
```

- `internal/ui` must not import `internal/cli` (cli imports ui). The recall function is injected through `ui.Options`.
- Assets live in `internal/ui/web/` and are embedded with `go:embed`. Plain HTML, CSS and ES modules: no framework, bundler, CDN, web font or npm dependency. No new Go module dependency.

## 4. Engine additions (Track 1)

### 4.1 Safe concurrent writes and `internal/domain/curate.go` (Track 1a)

Existing defects to fix first, each with a test that fails on the old code:

- **Touch** rewrites whole files from a stale scan, without the lock. New behaviour: take the store lock with a bounded wait (100 ms, needs a try-lock in all three `flock_*.go`), re-read each file inside the lock, and change only `last_used`. Skip a record whose file is missing or now has another id. On lock timeout skip the touch and write one runtime-log line; it is never an error for the caller.
- **Supersede** scans before locking, and **Add**'s supersede path rewrites the old record outside the lock. Both re-read under the lock.
- **Supersede** always sets `superseded_by` on the old record, and sets `supersedes` on the new one only when it is empty.

```go
type FileChange struct {
    Rel    string
    Before []byte // nil when the file did not exist
    After  []byte // nil when the file no longer exists
}
type Change struct {
    ID, Action string
    Files      []FileChange
    Committed  bool
    Reason     string // why Committed is false
}
func SetScope(root, id, scope string) (Change, error)
func ArchiveOne(root, id string) (Change, error)
func MarkReviewed(root, id string) (Change, error)  // keep: reviewed_at = today
func CiteOne(root, id string) (Change, error)       // uses+1, last_used, reviewed_at
func SupersedeOne(root, oldID, newID string) (Change, error)
func UndoChange(root string, c Change) (Change, error)
var ErrChanged, ErrNotFound, ErrInvalid, ErrGitBusy error
```

- Exact id only; an unknown or duplicated id is an error. The whole read-modify-write runs inside `store.WithLock` after a fresh scan.
- Validate a type-normalised copy (parsed front-matter holds numbers as strings; see `normalizeFront`). Write original values so unrelated front-matter bytes do not change. Refuse only violations the operation introduces, so a legacy record with an unrelated defect can still be curated.
- `SupersedeOne` refuses old == new, an inactive replacement and an already superseded old record. `SetScope` refuses the current scope. Operations need an active record.
- **File writes are all or nothing.** If one fails, restore the others from `Before` and return an error; if the restore fails, name the files left modified. Archive writes the `_archive/` copy before removing the original, so a crash leaves a duplicate and never a loss.
- **Git is best effort, matching the store contract.** If the reindex or commit fails, keep the change and return `Committed: false` with a reason. If HEAD already holds the resulting content (the Stop hook got there first), it counts as committed.
- `store.CommitPaths(root, rels, msg)`: one commit holding only those paths. A removed path is included only when it exists in HEAD; otherwise it is dropped from the index. Cases: tracked, staged only, untracked, home without commits, unrelated dirty and staged files present.
- Refuse writes with `ErrGitBusy` while a rebase or merge is in progress, and make `sync.CommitAll` refuse too, so the Stop hook cannot commit conflict markers.
- `UndoChange` compares the file with `After` ignoring `last_used`; any other difference returns `ErrChanged`. The restored file keeps the current `last_used`.

### 4.2 Transfer (P2)

- `ExportOptions.IDs []string`: optional exact-id filter, combined with the others.
- `ImportResult.Items []ImportItem{ID, Title, Layer, Scope, Outcome, Reason}`, outcome in `added|skipped|overwritten|superseded|blocked`, filled for dry-run and apply. Reasons never echo the matched secret.
- Import validates each record against the schema, rejects control characters in front-matter values, strips `reviewed_at`, runs the guard over the full front-matter and body, and makes one commit. The preview highlights `rule` records, because they are injected every session.
- Import bounds: total decompressed size 100 MiB and 10,000 entries, in addition to the per-entry limit. Exceeding a bound is an error, not truncation.

### 4.3 Score explanation

`domain.ScoreParts(rec, query, scope, w) []ScorePart{Name string; Value float64}` plus the decay multiplier; `Score` is computed from the same code, so the parts cannot drift. Existing score tests must pass unchanged. Names are fixed: `layer`, `title`, `tags`, `body`, `substring`, `confidence`, `scope`, `used_today`, `expired`, `inactive`, `recency`, `uses`. `(sum of parts) * decay == Score`.

`reviewed_at` is excluded from the text the substring bonus reads; otherwise keeping a record would raise its score for any prompt containing "review".

### 4.4 `internal/recall` (Track 1b)

Reads the log once per (size, mtime), tolerating and **counting** malformed lines. A missing log is an empty result. The window is 30 days.

```go
type Entry struct { Time time.Time; Event, Agent, Scope, Prompt string; IDs []string; Scores []float64 }
type Log struct { Entries []Entry; Malformed int; First time.Time }
func Load(root string) (*Log, error)
type RecordStats struct { Injections int; Share float64; ByAgent map[string]int; LastInjected time.Time }
type Stats struct { Recalls, WindowDays int; Records map[string]RecordStats; ScopedShare float64 }
func (l *Log) Stats(now time.Time, days int) Stats
func (l *Log) Sessions(limit int) []Entry // newest first
type Flag struct { ID string; Reasons, Recommended []string }
func Flags(recs []store.Record, l *Log, st Stats, now time.Time) []Flag
```

- `Recalls` = `user-prompt` rows in the window. `Injections` = those rows containing the id. `Share` = Injections / Recalls. `LastInjected` looks at every `inject` row in the whole log.
- `ScopedShare` = share of recalls with a scope other than `""` / `"-"`.

| reason | condition (active records only) | recommended |
|---|---|---|
| `expired` | expiry date passed | `archive` |
| `over_injected` | layer is not `rule`, >= 50 recalls, share >= 0.20 | `supersede`, `archive` |
| `never_injected` | layer lesson, decision or handoff; created >= 30 days ago; in no `inject` row; the log covers >= 30 days | `archive` |
| `no_evidence` | confidence < 1.0, no `evidence` field and no `Evidence` section in the body | `keep` |

`reviewed_at` within 90 days suppresses a record, except that `expired` is suppressed only when `reviewed_at` is on or after the expiry date. One flag per record with all its reasons, ordered expired, over_injected, never_injected, no_evidence, then share. **A record whose only reason is `no_evidence` is not part of the default queue or its total**; it appears only under its own filter, because it would otherwise swamp the queue.

## 5. Server (Track 3)

`mem ui [--port N] [--no-open] [--name LABEL]`. Default port 0 (random). Without `--name` the label is the home's directory name. Ctrl-C shuts down cleanly.

### 5.1 Security requirements

- S1. Bind 127.0.0.1 only. No flag to change it.
- S2. 32 random bytes per run as a bearer token. The opened URL carries only a **single-use code** in the fragment, valid 60 seconds, exchanged by `POST /api/session` for the token, which lives in `sessionStorage`. The URL is also printed. The browser opener receives a private temporary redirect page, never the URL, because process arguments are visible to other local users. Every other `/api/` request needs `Authorization: Bearer`; compare in constant time. No cookies.
- S3. On every request, static assets included: reject a `Host` other than `127.0.0.1:<port>` or `localhost:<port>` (DNS rebinding). Reject a present `Origin` that is not one of the two.
- S4. CSP `default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`, plus `nosniff`, `no-referrer`, and `no-store` on `/api/`.
- S5. Record text, titles and log excerpts are untrusted. The client uses `textContent` only; no `innerHTML`, `eval`, inline script or inline handler, and no links built from record text.
- S6. A record is private when `sensitivity` is `private` **or** its body is AGE-encrypted. Until an explicit reveal, withhold its body, `evidence`, `problem`, `predicted`, `observed`, and any title derived from the body, everywhere: lists, search, recall, sessions. Quarantined records are never revealed. Reveal without a configured key returns `conflict`. The hooks never inject a private record, so recall lists none and none is flagged `never_injected`.
- S7. Request bodies are bounded (JSON 64 KiB, import 20 MiB); server timeouts are set.
- S8. Nothing is sent off the machine except an explicit Sync (P2). The Inspector uses dense search only when the embedding URL is loopback, and reports `dense: on|off|skipped_remote`.
- S10. `mem init` ignores `ops/recall-log.jsonl`. `/api/status` sets `log_ignored: false` when git would commit it, the UI warns, and Sync (P2) refuses.
- S9. No absolute path, token or prompt text in logs or error responses.

### 5.2 API

JSON. `internal/ui/testdata/contract.json` holds one example per endpoint; it is the frozen contract for both the server tests and the client mock. Errors: `{"error":{"code","message"}}` with codes `bad_request` 400, `unauthorized` 401, `forbidden` 403, `not_found` 404, `conflict` 409, `changed` 409 (undo refused, entry dropped from the stack), `git_busy` 409, `too_large` 413, `internal` 500.

| method, path | request |
|---|---|
| POST `/api/session` | `{code}` (no bearer) |
| GET `/api/status` | |
| GET `/api/inbox` | `?reason=` |
| GET `/api/records` | `?q=&layer=&scope=&source=&status=&flag=&limit=&offset=`, filters repeatable |
| GET `/api/records/{id}` | |
| GET `/api/records/{id}/history` | |
| POST `/api/records/{id}/reveal` | |
| POST `/api/records/{id}/action` | `{action: keep, cite, archive, scope or supersede; scope?; with?}` |
| POST `/api/undo` | |
| POST `/api/recall` | `{prompt, scope}` |
| GET `/api/sessions` | `?limit=` |
| P2: POST `/api/sync`, `/api/export`, `/api/import/preview`, `/api/import/apply` | defined with P2 |

- Record: `share` is null when there are no recalls. `title` is `""` when withheld; the client then shows "(ซ่อน title)".
- Records: `q` uses the engine search, else sort by `last_used` desc then id. Default status is `active`; `status=all` lifts it. `limit` defaults to 50, max 200. Facets count the whole store.
- Status: `ahead` is null without an upstream; `dirty` is a count of changed paths. `handled` counts successful actions minus undos in this server run.
- Action: `leaves_inbox` tells the client whether the item is gone. `keep` and `cite` always clear it; `scope` does not.
- Undo keeps the last 20 actions of this run, newest first.
- Recall shares the hook's selection code, extracted from `hookEngine.Recall`, including its 1,000-character cap on harness prompts and two-content-token minimum (`too_short: true`). It writes nothing: no touch, log row, runtime-log line or index creation. Scope defaults to empty, like the hook.
  - `others` holds up to 10 records from a second selection with a near-zero threshold, minus the picks; `cut_reason` is `below_threshold` or `over_limit`. Layers are cut by fused rank, so an `over_limit` record can outscore a pick, and the UI says so.
  - `rendered` is `full`, `partial` or `none` against the real character budget; `rendered_text` is the exact block, with private text withheld.
- Log data is labelled "ถูกเลือก" (selected), not "received": a selected record can be cut by the character budget.
- Writes are serialised in the server.

## 6. Client (Track 2)

Layout follows the approved mockups: left navigation (Inbox, Browse, Recall Inspector; Import / Export in P2), top bar with search, store name chip and sync state. Light theme, teal accent `#0f6b6e`, system Thai-capable sans stack, minimum 14px body text, line-height 1.5, contrast >= 4.5:1. Thai copy with English technical terms. Corrections to the mockups:

- No effect claim on "change scope". When `scope_effective` is false, show: "hook ตอนนี้ไม่ได้ส่ง scope การแก้ scope จึงยังไม่ลดการ inject".
- Score columns come from `parts`; nothing is hard-coded. No `archived` status filter.
- P1 shows sync status only, with the hint to run `mem sync`. When `has_remote` is false show "local only ไม่มี remote" neutrally, with no hint. P2 adds the button, which asks for confirmation and states how many files will be committed and pushed.
- `committed: false` is shown as "บันทึกแล้ว แต่ยังไม่ commit" with the reason, not as a failure.

Keys in Inbox: up/down move, `K` keep, `C` cite, `A` archive, `S` supersede (pick a replacement), `G` scope, `Z` undo; `/` focuses search. Ignored while typing, with a modifier, during IME composition, or while a request is in flight. Use `event.code` so they work on a Thai layout. Every action is also a button. After an action, focus moves to the next item and an `aria-live` region announces the result.

States: loading, empty, error with retry, unauthorized (rerun `mem ui`), server stopped, private body hidden.

Usable from 1024px wide; below that the detail stacks under the list. Phones are out of scope.

## 7. Tests

- Domain: section 4.1 defects each have a test that fails on the old code. Each operation runs on records parsed from disk, against a temp git home with unrelated dirty and staged files; a held `index.lock` gives `Committed: false` with the change kept; a failed file write leaves bytes identical; undo works after a touch and is refused after a real edit; a stale Touch cannot revert an action or resurrect an archived record; concurrent cites lose nothing.
- Transfer (P2): secret in the title blocked; bounds; ids filter; private skipped.
- Recall: malformed lines, empty log, each flag boundary, rules never flagged.
- Server: each of S1 to S7 has a test that fails when the check is removed; recall leaves the home byte-identical; hook and inspector pick the same ids.
- CLI: `mem ui` integration test, command count 33, generated docs.
- Browser: real server over a synthetic home, driven by Playwright (run locally, not committed as a dependency).

## 8. Out of scope

Making the hook send a scope is a **separate change**: it alters recall for every agent and past prompts cannot be replayed to measure it. First step there: log the inferred project without using it.

Phone layout, remote access, multiple stores in one window, body editing, bulk actions, graph view, tag clean-up, deleting records, native Windows hardening beyond building and passing CI.
