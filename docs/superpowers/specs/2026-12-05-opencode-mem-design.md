# Opencode-Mem-style memory CLI for Termux — Design

Date: 2026-12-05
Status: approved (2026-12-05)
Reference: https://github.com/Gentleman-Programming/opencode-mem (MIT)

## Intent and why

Build a local-first persistent memory tool for AI coding agents that runs natively on
Termux/Android ARM64. The reference project (Opencode-Mem) is a Go binary over SQLite+FTS5 with
MCP, HTTP, TUI and cloud interfaces. We rebuild it as a Go CLI with the memory core, a
local HTTP server and daemon, a Bubbletea TUI, git-friendly sync and optional cloud
replication, plus a TypeScript MCP server, without cgo, glibc, or a JS bundler.

Why: Termux has no glibc, no prebuilt native npm modules for Android, and limited space.
The design therefore keeps every native dependency pure Go (modernc.org/sqlite) and keeps
the Node side dependency-light (stdio MCP over the CLI).

## Goals

- A Go CLI + SQLite memory store that compiles with `go build` on Termux ARM64, no cgo.
- The core memory model: sessions, observations, prompts, relations, versions, FTS5 search.
- Agent-facing behaviour: proactive save, search, context, progressive disclosure.
- A local HTTP API and an optional daemon for shared access.
- A terminal UI for humans, and sync/backup that survives moving devices.
- Optional self-hosted cloud replication, with local SQLite as the source of truth.
- A TypeScript MCP server (stdio) exposing `mem_*` tools, deployable locally.
- Simple install: `pkg install golang sqlite nodejs`, `go build`, `npm i`.

## Non-goals

- Multi-agent installer magic (writing configs for 14 agents).
- Vector embeddings / semantic search (schema column reserved, not implemented).
- Bit-for-bit compatibility with the reference database format.
- A hosted multi-tenant service, billing, or a marketing dashboard.

## Anti-goals

- Any cgo SQLite binding, prebuilt native node addon, or bundler in the required path.
- Storing secrets or raw tool dumps as memories.
- Shipping a "memory" that silently loses data on schema upgrade.

## Constraints

- Platform: Termux on Android ARM64 (`GOOS=android`, `CGO_ENABLED=0`).
- Go toolchain from `pkg install golang`; Node from `pkg install nodejs`.
- SQLite must be pure Go: `modernc.org/sqlite` (the reference uses the same driver).
- FTS5 with trigram tokenizer + `remove_diacritics 1` for substring search.
- The TS MCP server must not depend on any native npm module.
- Data lives under `$XDG_DATA_HOME/opencode-mem` (default `~/.local/share/opencode-mem`).
- One writer at a time is fine; use WAL and a busy timeout.

## Approaches considered

- **(a) Core engine + CLI + TS MCP**: the usable 80%; pure Go, no service to
  supervise, MCP spawns the CLI per call.
- **(b) (a) + local HTTP server + daemon**: adds `opencode-mem serve`, a JSON API and a
  background process, so plugins and multiple agents share one warm process.
- **(c) (b) + sync/cloud + TUI** (chosen): the full local-first architecture: a
  Bubbletea terminal UI, git-friendly chunk sync between devices, and optional
  self-hosted cloud replication.
- (c) was chosen to mirror the reference's product shape end-to-end. The cloud server is
  kept optional and SQLite-backed (see Sync, Cloud and TUI) so the whole stack still
  builds and runs on Termux.

## Architecture

```
agent (Claude Code / OpenCode / ...)
   │ stdio MCP
   ▼
mcp/  (TypeScript) ──spawn──► opencode-mem (Go CLI) ──► internal/store (SQLite + FTS5)
   │                              │                      ▲
   │ OPENCODE_MEM_URL (optional)        ▼                      │
   └──────────────► opencode-mem serve ──┘          opencode-mem tui ─┘
                        ▲
                   opencode-mem daemon (background) ──► internal/sync ──► git dir / cloud remote
```

- `opencode-mem` is the single writer and source of truth; the HTTP server, daemon, TUI and
  sync all use the same `internal/store`.
- The MCP server defaults to spawning `opencode-mem <cmd> --json`. If `OPENCODE_MEM_URL` is set it
  calls the HTTP API instead, so many agents can share one warm process.
- Sync and cloud replicate the local store; they never own the data.
- Project identity is resolved from the current working directory (git origin name,
  else the toplevel directory basename), with a `--project` override.

## Data model (SQLite)

```sql
sessions(id TEXT PK, project TEXT, directory TEXT, started_at TEXT, ended_at TEXT, summary TEXT)

observations(
  id INTEGER PK AUTOINCREMENT,
  session_id TEXT NOT NULL,
  type TEXT NOT NULL,            -- bugfix|decision|architecture|discovery|pattern|config|preference|policy
  title TEXT NOT NULL,
  content TEXT NOT NULL,
  project TEXT,
  scope TEXT NOT NULL DEFAULT 'project',   -- project|personal|global
  topic_key TEXT,
  normalized_hash TEXT,
  revision_count INTEGER NOT NULL DEFAULT 1,
  duplicate_count INTEGER NOT NULL DEFAULT 1,
  last_seen_at TEXT,
  pinned INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  deleted_at TEXT,
  review_after TEXT,
  superseded_by INTEGER
)

observation_versions(id INTEGER PK, observation_id INTEGER, title TEXT, content TEXT,
                     version INTEGER, created_at TEXT)

user_prompts(id INTEGER PK, session_id TEXT, content TEXT, project TEXT, created_at TEXT)

memory_relations(id INTEGER PK, source_id INTEGER, target_id INTEGER,
                 relation TEXT,          -- related|compatible|scoped|supersedes|conflicts_with|not_conflict
                 confidence REAL, judgment_status TEXT DEFAULT 'pending',
                 created_at TEXT)

observations_fts USING fts5(title, content, type, project, topic_key,
  tokenize='trigram remove_diacritics 1', content='observations', content_rowid='id')
prompts_fts     USING fts5(content, project,
  tokenize='trigram remove_diacritics 1', content='user_prompts', content_rowid='id')
```

Indexes: session/project/type/created, `(topic_key, project, scope, updated_at DESC)`,
`(normalized_hash, project, scope, type, title, created_at DESC)`, `deleted_at`.

Rules carried over from the reference:
- Exact dedupe in a rolling window on `hash+project+scope+type+title`; duplicates bump
  `duplicate_count`/`last_seen_at` instead of inserting.
- `topic_key` upsert: same `project+scope+topic_key` updates in place, `revision_count++`,
  and writes an `observation_versions` row.
- Soft delete by default; hard delete with `--hard`.
- FTS triggers keep the index in sync on insert/update/delete.
- Review dates by type (3/6/12 months); overdue entries are flagged `needs_review`,
  never hidden.
- Schema version in `PRAGMA user_version`, forward-only migrations in a single
  transaction, migration lock file.

## CLI surface (Go, cobra)

```
opencode-mem init                     create data dir + database
opencode-mem save                     --title --type --content [--project] [--scope] [--topic-key] [--session]
opencode-mem search <query>           [--project] [--type] [--scope] [--limit] [--json]
opencode-mem context                  [--project] [--limit] [--json]
opencode-mem get <id>                 full observation + versions [--json]
opencode-mem timeline <id>            neighbours in the same session [--json]
opencode-mem update <id>              --title --content
opencode-mem delete <id>              [--hard]
opencode-mem pin|unpin <id>
opencode-mem session start|end|summary
opencode-mem prompt save|search
opencode-mem projects                 list known projects
opencode-mem stats                    counts by type/project/scope
opencode-mem doctor                   integrity + FTS + schema checks
opencode-mem serve                    run the local HTTP API [--foreground] [--addr 127.0.0.1:0]
opencode-mem daemon start|stop|status|logs
opencode-mem tui                      terminal UI (search, detail, recent, stats)
opencode-mem export --out <dir>       write chunked JSONL snapshot (git-friendly)
opencode-mem import --from <dir>      apply chunks idempotently
opencode-mem sync push|pull|status    sync with a remote [--remote <name>]
opencode-mem remote add|list|remove   manage remotes (url + token)
opencode-mem cloud serve              run the remote server [--addr] [--db path]
opencode-mem cloud enroll             configure this device against a remote
opencode-mem backup --out <file>      single-file backup     opencode-mem restore --from <file>
```

The Go MCP fallback (`opencode-mem mcp`) is **deferred**: the TypeScript server is the only MCP
path in v1. Keeping one tool-surface implementation halves the interface work and avoids
pulling in `mcp-go`.

### Session identity

`observations.session_id` stays `NOT NULL`, and sessions are created on demand, never
required from the caller:

- Default session id: `manual-save-<project>` (the reference's manual-save convention),
  auto-inserted with the cwd as `directory` on first write.
- `--session <id>` or `OPENCODE_MEM_SESSION_ID` overrides it.
- `mem_session_start` / `opencode-mem session start` creates a fresh explicit session and
  returns its id; agents that want lifecycle tracking thread it through.
- `mem_session_end` / `mem_session_summary` update or close the row.
- A write with an unknown explicit session id auto-creates that row rather than failing.

### JSON contract (the Go ↔ TypeScript boundary)

Every command accepts `--json` and prints exactly one JSON document to stdout:

```json
{ "ok": true,  "data": { ... } }
{ "ok": false, "error": { "code": "not_found", "message": "observation 42 does not exist" } }
```

- Human output is the default; `--json` is always available, on reads and writes.
- Diagnostics and logs go to stderr and never pollute stdout.
- Exit codes: `0` ok, `1` runtime error, `2` usage error. The MCP bridge treats
  `ok:false` or a non-zero exit as an MCP `isError: true` result carrying the message.
- Lists carry `{ "items": [...], "total": n, "limit": n, "offset": n }`.

## Local HTTP API (`opencode-mem serve`)

JSON over `127.0.0.1` (loopback only), same envelope as the CLI: `{ok,data}` /
`{ok,error}`. Auth is a bearer token generated on first run at
`$DATA_DIR/token` (mode `0600`), required on every request except `/health`.

```
GET  /health                     {status, version, db, fts}
POST /observations               save            GET /observations?q=&project=&type=&scope=&limit=
GET  /observations/{id}          full + versions
PATCH /observations/{id}         update
DELETE /observations/{id}        soft (hard=true query for hard)
POST /observations/{id}/pin     POST /observations/{id}/unpin
GET  /context                   ?project=&limit=
GET  /timeline/{id}
POST /prompts                   GET /prompts?q=&project=
POST /sessions                  GET /sessions?project=
POST /sessions/{id}/end         POST /sessions/{id}/summary
GET  /projects                  GET /stats
POST /relations                 judge/compare verdicts
GET  /doctor
```

- `--addr 127.0.0.1:0` picks a free port and writes it to `$DATA_DIR/server.json`
  (`{url, pid, started_at}`) so the daemon and MCP can discover it.
- Requests are serialized through the store's single-writer connection; reads may run
  concurrently (WAL).

## Daemon (`opencode-mem daemon`)

- `start` launches `opencode-mem serve` detached, writes `$DATA_DIR/daemon.pid`, waits for
  `/health`, and prints the URL. Double-start is a no-op if the pid is alive.
- `stop` sends SIGTERM, waits, removes the pidfile; a stale pidfile is cleaned up.
- `status` reports pid, URL, uptime, and DB size; `logs` tails `$DATA_DIR/daemon.log`.
- Logs are rotated at 5 MB, one backup.
- The daemon is not required: every command works standalone against SQLite.

## MCP surface (TypeScript, stdio)

`@modelcontextprotocol/server` + `@modelcontextprotocol/server/stdio` (the current SDK;
`registerTool` with a `zod/v4` `inputSchema`), no native modules. Each tool validates
input, spawns `opencode-mem <cmd> --json` (or calls the HTTP API when `OPENCODE_MEM_URL` is set), and
returns the result as MCP text content.

Tools: `mem_save`, `mem_search`, `mem_context`, `mem_get_observation`, `mem_update`,
`mem_delete`, `mem_pin`, `mem_unpin`, `mem_save_prompt`, `mem_search_prompts`,
`mem_session_start`, `mem_session_end`, `mem_session_summary`, `mem_stats`,
`mem_list_projects`, `mem_judge`, `mem_compare`, `mem_suggest_topic_key`, `mem_doctor`.

### Relations and judgment (no LLM in v1)

- `mem_suggest_topic_key` is a deterministic heuristic: `<type-family>/<slug(title)>`
  (e.g. `architecture/auth-model`), with the family derived from `type`.
- `mem_judge` and `mem_compare` persist a verdict the **agent** already reached: they
  write a `memory_relations` row (`source_id`, `target_id`, `relation`, `confidence`,
  `judgment_status='resolved'`). No model call happens inside Opencode-Mem.
- Saving an observation whose `topic_key` matches an existing one records a
  `supersedes` relation from the new revision to the old and sets `superseded_by`.
- Conflict candidates (same topic, different content) surface as
  `judgment_status='pending'` in `mem_context`; the agent resolves them with
  `mem_judge`.

### Project identity and scope

- `project` is a normalized name: the git origin repo name when available, else the
  toplevel directory basename, lowercased and trimmed. Two clones of the same repo map
  to one project. `--project` overrides it. Sessions additionally store the absolute
  `directory`.
- Every CLI/MCP write resolves a project from the cwd; a NULL project is only possible
  for imported/legacy rows and is treated as `global`.
- `scope`: `project` entries are visible only in their project; `global` entries are
  visible everywhere; `personal` entries are visible only when explicitly requested.
  Default search/context filter = `project + global`. `--scope personal` (or
  `--all-scopes`) widens it. Pinned entries are always included in context.


Registration in an agent config:

```json
{ "mcpServers": { "opencode-mem": {
  "command": "node",
  "args": ["/path/to/opencode-mem/mcp/dist/index.js"],
  "env": { "OPENCODE_MEM_BIN": "/path/to/opencode-mem/bin/opencode-mem" }
} } }
```

## Install (Termux)

```sh
pkg install golang sqlite nodejs
git clone <repo> ~/opencode-mem && cd ~/opencode-mem
go build -trimpath -ldflags "-s -w" -o bin/opencode-mem ./cmd/opencode-mem
cd mcp && npm ci && npm run build
```

The build sets `CGO_ENABLED=0` explicitly (Termux's Go defaults to cgo enabled), so the
pure-Go SQLite driver is used and no glibc or NDK is involved.

## Sync, Cloud and TUI

### Sync (git-friendly chunks)

- Export writes `manifest.json` (`{version, chunks:[{id, sha256, count, from_seq, to_seq}]}`)
  plus `chunks/<id>.jsonl.gz`: one JSON object per line for sessions, observations,
  versions, prompts and relations, each with a stable `sync_id` (UUID) and a monotonic
  `seq` from a local `sync_mutations` journal.
- Import is idempotent: it applies chunks not already recorded in `sync_chunks`, upserts
  by `sync_id`, and skips no-op writes. Conflicts resolve last-writer-wins on
  `updated_at`, with the losing row kept in `observation_versions`.
- Deletes travel as tombstones (`sync_delete_tombstones`), never as absence.
- The export directory can live in a git repo: chunks are content-addressed, so only new
  files appear as diffs.

### Cloud (optional, self-hosted)

- `opencode-mem cloud serve` exposes the same envelope over HTTP with bearer auth; storage is
  the **same SQLite store** (not Postgres), keyed by `(project, sync_id)`. This is a
  deliberate deviation from the reference to keep Termux deployment dependency-free.
- Devices enroll with a URL + token (`opencode-mem remote add`, `opencode-mem cloud enroll`);
  `sync push` uploads pending mutations, `sync pull` fetches remote chunks and imports
  them through the same idempotent path.
- Autosync runs in the daemon: debounce, exponential backoff, and a status line in
  `opencode-mem sync status` (`idle|pushing|pulling|error`, last success, next retry).
- Local SQLite remains the source of truth; cloud is replication, never the owner.

### TUI (`opencode-mem tui`, Bubbletea)

Four views: **search** (live FTS query), **detail** (full observation, versions,
relations), **recent** (context/timeline), **stats** (counts by type/project/scope).
Keys: `/` search, `enter` open, `esc` back, `p` pin, `d` delete (confirm), `t` timeline,
`q` quit. Reads use the store directly; writes go through the same store methods as the
CLI, so the TUI cannot diverge from CLI behaviour.

## Testing

- Go: table-driven tests per store operation (save/dedupe/upsert/search/soft-delete),
  FTS behaviour, migration from empty and from one older schema, CLI golden JSON,
  HTTP handler tests with `httptest`, daemon lifecycle with a temp data dir, export/import
  round-trip (including tombstones and duplicate chunks), cloud sync between two stores,
  and TUI model tests (update/render, no terminal needed).
- TS: MCP tool tests with a fake `OPENCODE_MEM_BIN` script and a fake HTTP server; schema
  validation tests.
- Manual: build on Termux ARM64, run `opencode-mem doctor`, drive the MCP server with an agent,
  start/stop the daemon and confirm one shared process serves two agents, sync two
  devices through a git remote, and use the TUI over `ssh`/tmux.

## Calls I made (correctable)

- Binary/module name `opencode-mem` for drop-in familiarity; rename is trivial.
- MCP talks to the CLI by default and to the HTTP API when `OPENCODE_MEM_URL` is set: one
  memory implementation, no native node module.
- HTTP is loopback-only with a `0600` bearer token; the daemon is optional and every
  command still works standalone.
- Project root = git origin name of cwd, else cwd basename; sessions keep the directory.
- Default session `manual-save-<project>`, auto-created; explicit sessions opt-in.
- `--json` envelope `{ok,data}` / `{ok,error}` on every command and endpoint; MCP maps
  failures to `isError`.
- Relations are agent-judged in v1 (no LLM, no embeddings); `mem_suggest_topic_key` is
  a slug heuristic.
- Default visibility = project + global; personal only on request; pinned always in context.
- The Go MCP fallback (`opencode-mem mcp`) is deferred; TypeScript is the only MCP path in v1.
- Sync moves gzipped JSONL chunks with tombstones and stable `sync_id`s; the export
  directory doubles as a git-synced backup.
- The cloud server reuses the SQLite store instead of Postgres: same protocol, no extra
  service or driver to install on Termux.
- The TUI is Bubbletea and calls the same store methods as the CLI, so it cannot diverge.


## What is left to the builder

- Exact review-date policy table and pruning defaults.
- Ranking of search results (FTS rank + recency + pinned boost).
- Context budget (how many tokens `mem_context` returns).
- Sync chunk size and autosync debounce/backoff constants.
- Cloud deployment notes (reverse proxy, TLS termination, token rotation).
- TUI layout polish and keybindings beyond the listed defaults.
- Migration list as the schema evolves.
