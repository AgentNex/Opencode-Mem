# Opencode-Mem

Local-first memory for AI coding agents.

Opencode-Mem stores the decisions, fixes, discoveries and preferences an agent learns
while working, in a local SQLite database with full-text search, and gives them
back through a Go CLI, a TypeScript MCP server, a local HTTP API, a background
daemon and a terminal UI. It is built for **Termux on Android ARM64**: no cgo,
no glibc, no NDK, no native npm modules and no JS bundler.

- **Go CLI** (`bin/opencode-mem`): save/search/context, sessions and prompts,
  relations, backup/restore, export, remotes, cloud server, TUI.
- **MCP server** (`mcp/`, `opencode-mem-mcp`): stdio tools for agents, in both CLI mode
  and HTTP mode.
- **Local HTTP API + daemon**: one warm process shared by many agents.
- **Sync/cloud**: chunked JSONL export, a git-friendly journal and an optional
  self-hosted HTTP relay backed by the same SQLite store.

## Why pure Go (no cgo)

Termux has no glibc and no Android NDK, and its Go defaults to `CGO_ENABLED=1`.
A cgo SQLite binding would therefore not build or run. Opencode-Mem uses
`modernc.org/sqlite`, a pure-Go SQLite with FTS5, and every build sets
`CGO_ENABLED=0` explicitly (see `scripts/build-termux.sh` and the `Makefile`).
The MCP server is plain TypeScript compiled with `tsc`, so `npm` never needs a
native addon or a bundler.

## Install (one line)

```sh
curl -fsSL https://raw.githubusercontent.com/AgentNex/Opencode-Mem/main/install.sh | sh
```

Downloads the latest release for your OS/arch, verifies its SHA-256 against the
published `checksums.txt`, and installs to `$PREFIX/bin` on Termux (else
`~/.local/bin`). Set `OPENCODE_MEM_VERSION=v0.1.0` to pin a release, or
`OPENCODE_MEM_INSTALL_DIR` to choose the destination.

## Install on Termux (from source)

```sh
pkg install golang sqlite nodejs git
git clone https://github.com/AgentNex/Opencode-Mem.git ~/opencode-mem
cd ~/opencode-mem
./scripts/build-termux.sh
```

The script checks for `go`, `node` and `npm`, builds `bin/opencode-mem` with
`CGO_ENABLED=0`, runs `npm ci && npm run build` in `mcp/`, then runs
`opencode-mem init` and `opencode-mem doctor` against a temporary data directory. It is
idempotent and fails fast (`set -eu`).

Equivalent manual build:

```sh
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/opencode-mem ./cmd/opencode-mem
(cd mcp && npm ci && npm run build)
```

The `sqlite` package is only for the `sqlite3` shell to inspect `opencode-mem.db` by
hand. The MCP package requires Node >= 24 (see `mcp/package.json` engines).

Put `bin/opencode-mem` on `PATH`, or point `OPENCODE_MEM_BIN` at it from the MCP config:

```sh
export PATH="$HOME/opencode-mem/bin:$PATH"
```

## Quick start

```sh
opencode-mem init
opencode-mem save --type decision --title "Use pure-Go SQLite" \
  --content "modernc.org/sqlite keeps Termux builds free of cgo."
opencode-mem search "sqlite"
opencode-mem context
opencode-mem doctor
```

Every command accepts `--json` for the machine envelope
`{"ok":true,"data":...}` / `{"ok":false,"error":{...}}` and `--data-dir` to
override the data directory for one invocation.

## Data directory and project identity

The data directory resolves in this order:

1. `$OPENCODE_MEM_DATA_DIR`
2. `$XDG_DATA_HOME/opencode-mem`
3. `~/.local/share/opencode-mem`

It contains `opencode-mem.db` (SQLite + FTS5), `token` (HTTP bearer token),
`server.json` (running API URL/PID), `daemon.pid`, `daemon.log` and
`remotes.json` (sync remotes, mode `0600`).

The project is resolved from the current directory: the git origin name, else
the current directory's basename. Use `--project` to override it.

## CLI reference

```
opencode-mem init                 create the data directory and database
opencode-mem save                 save a memory (--title --type --content, optional
                            --project --scope --topic-key --session)
opencode-mem search [query]       full-text search (--type --scope --limit --offset
                            --all-scopes)
opencode-mem context              pinned memories first, then recent ones
opencode-mem get <id>             one memory with versions and relations
opencode-mem timeline <id>        memories around it in its session
opencode-mem update <id>          replace title/content, keeping a version
opencode-mem delete <id>          soft delete (--hard to remove the row)
opencode-mem pin <id> / unpin <id>
opencode-mem projects             list known projects
opencode-mem stats                counts by type, project and scope
opencode-mem doctor               schema, integrity and FTS check
opencode-mem suggest-topic-key    slug a stable topic key from type + title
opencode-mem judge / compare      record a relation verdict between memories
opencode-mem session start|end|summary
opencode-mem prompt save|search
opencode-mem backup <path> / restore <path>
opencode-mem export --out <dir>   write manifest.json + chunks/ JSONL
opencode-mem import --from <dir>  replay an exported snapshot into this store
opencode-mem remote add|list|remove
opencode-mem cloud serve|enroll
opencode-mem sync push|pull       replicate with a remote (--remote if several)
opencode-mem sync status [remote] per-remote replication state
opencode-mem serve                local HTTP API (loopback only)
opencode-mem daemon start|stop|status
opencode-mem tui                  interactive browser
```

## MCP server

The MCP server is in `mcp/` and is built to `mcp/dist/src/index.js`. Add an
`opencode-mem` entry to your client's `mcpServers` config. Use absolute paths: MCP
clients often start the server from a different working directory.

### CLI mode (default)

The server spawns `opencode-mem <command> --json` per tool call:

```json
{
  "mcpServers": {
    "opencode-mem": {
      "command": "node",
      "args": ["/path/to/opencode-mem/mcp/dist/src/index.js"],
      "env": { "OPENCODE_MEM_BIN": "/path/to/opencode-mem/bin/opencode-mem" }
    }
  }
}
```

Each call resolves the project from the server's working directory unless the
tool takes a `project` argument.

### HTTP mode

Start the daemon (or `opencode-mem serve`), then point the server at the API:

```sh
DATA_DIR="${OPENCODE_MEM_DATA_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/opencode-mem}"
opencode-mem daemon start          # writes $DATA_DIR/server.json with the URL
cat "$DATA_DIR/server.json"  # {"url":"http://127.0.0.1:<port>",...}
export OPENCODE_MEM_URL="http://127.0.0.1:<port>"   # the url from server.json
export OPENCODE_MEM_TOKEN="$(cat "$DATA_DIR/token")"
```

```json
{
  "mcpServers": {
    "opencode-mem": {
      "command": "node",
      "args": ["/path/to/opencode-mem/mcp/dist/src/index.js"],
      "env": {
        "OPENCODE_MEM_URL": "http://127.0.0.1:<port>",
        "OPENCODE_MEM_TOKEN": "<token from $DATA_DIR/token>"
      }
    }
  }
}
```

HTTP mode avoids spawning a process per tool call; the tool results are the
same as in CLI mode.

| Variable | Default | Meaning |
| --- | --- | --- |
| `OPENCODE_MEM_BIN` | `opencode-mem` | CLI the server spawns in CLI mode |
| `OPENCODE_MEM_URL` | unset | Use this HTTP API instead of spawning the CLI |
| `OPENCODE_MEM_TOKEN` | unset | Bearer token for the HTTP API |

Tools: `mem_save`, `mem_search`, `mem_context`, `mem_get_observation`,
`mem_update`, `mem_delete`, `mem_pin`, `mem_unpin`, `mem_save_prompt`,
`mem_search_prompts`, `mem_session_start`, `mem_session_end`,
`mem_session_summary`, `mem_stats`, `mem_list_projects`, `mem_judge`,
`mem_compare`, `mem_suggest_topic_key`, `mem_doctor`.

`mem_judge` and `mem_compare` only persist a verdict the agent already reached;
no model runs inside Opencode-Mem.

## Daemon and HTTP API

`opencode-mem serve` runs the API in the foreground on loopback
(`--addr`, default `127.0.0.1:0`) and writes `server.json` for discovery.
`opencode-mem daemon start` launches it in the background; `daemon status` and
`daemon stop` manage it. Every route except `GET /health` requires
`Authorization: Bearer <token>`, where the token is `$DATA_DIR/token`.

Routes include `POST/GET /observations`, `GET /observations/{id}`,
`PATCH/DELETE /observations/{id}`, `POST /observations/{id}/pin|unpin`,
`GET /context`, `GET /timeline/{id}`, `POST/GET /prompts`, `POST/GET
/sessions`, `GET /projects`, `GET /stats`, `GET /suggest-topic-key`,
`POST /relations` and `GET /doctor`.

`opencode-mem serve` refuses a non-loopback address: the API is local-only by design.

## Sync, export and cloud

The local SQLite database is always the source of truth; a remote only relays
the sync journal between stores. Export writes a content-addressed snapshot:

```sh
opencode-mem export --out ~/opencode-mem-sync
# manifest.json: {version, chunks:[{id, sha256, count, from_seq, to_seq}]}
# chunks/<id>.jsonl.gz: journaled observations and prompts (save, update,
#                       pin, delete), each with a stable sync_id and a seq
```

Only observations and prompts are journaled, so only they replicate. Sessions,
archived versions and relation verdicts are not sent: a conflict is resolved
last-writer-wins on `updated_at` and the losing version is archived locally,
while sessions and relation verdicts stay device-local for now.

Chunks are content-addressed, so the export directory doubles as a git-backed
backup: only new files appear as diffs. `opencode-mem import --from <dir>` replays
one back: store-level import is idempotent, applies tombstones for deletes, and
resolves conflicts last-writer-wins on `updated_at`.

Remotes live in `$DATA_DIR/remotes.json` (mode `0600`):

```sh
opencode-mem remote add origin https://memory.example.com --token "$TOKEN"
opencode-mem remote list
opencode-mem remote remove origin
```

Run the optional self-hosted relay with the same SQLite store:

```sh
opencode-mem cloud serve --addr 127.0.0.1:8787
opencode-mem cloud serve --addr 0.0.0.0:8787 --tls-cert cert.pem --tls-key key.pem
opencode-mem cloud enroll https://memory.example.com --name origin --token "$TOKEN"
```

The server listens on loopback by default. A non-loopback address is refused
unless TLS is configured (`--tls-cert`/`--tls-key`) or `--insecure-http` is
passed for a TLS-terminating proxy. Protocol: `POST /sync/push` (chunk ids are
idempotency keys), `GET /sync/pull?since=N&limit=M` (bounded pages with
`head`, `next_cursor`, `has_more`) and public `GET /health`. See
[docs/CLOUD-SYNC.md](docs/CLOUD-SYNC.md).

Replicate through a configured remote:

```sh
opencode-mem sync push                     # one remote configured
opencode-mem sync push --remote origin     # choose when several are configured
opencode-mem sync pull --remote origin
opencode-mem sync status                   # per-remote state, last error, next retry
```

A push acknowledges mutations for the whole store, so it has a single target:
with more than one remote configured, `--remote <name>` is required. The
daemon's autosync follows the same rule: it syncs only the first configured
remote and logs that choice. Pull cursors are kept per remote, so another
remote can still be pulled explicitly.

## TUI

`opencode-mem tui` opens a Bubbletea browser scoped to the current project, reading
and writing through the same store methods as the CLI.

Views: search, detail (versions + relations), recent and stats, plus timeline.

Keys: `/` search, `enter` open, `esc` back, `r` recent, `t` timeline/stats,
`p` pin, `d` delete (`y`/`n` confirm), `j`/`k` or arrows move, `q` quit.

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

- `opencode-mem` is the single writer and source of truth; the HTTP server, daemon,
  TUI and sync all use the same `internal/store`.
- The MCP server defaults to spawning `opencode-mem <cmd> --json`; with `OPENCODE_MEM_URL`
  set it calls the HTTP API instead, so many agents can share one warm process.
- Sync and cloud replicate the local store; they never own the data.

## Development

```sh
make build     # CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/opencode-mem ./cmd/opencode-mem
make test      # CGO_ENABLED=0 go test ./...
make mcp       # cd mcp && npm ci && npm run build
make tidy      # CGO_ENABLED=0 go mod tidy
make clean     # remove bin/ and mcp/dist/ (not node_modules)
make termux    # ./scripts/build-termux.sh end to end
```

MCP tests: `cd mcp && npm test`.

More docs: [MCP setup](docs/MCP-SETUP.md), [cloud sync](docs/CLOUD-SYNC.md),
and the [design](docs/superpowers/specs/2026-12-05-opencode-mem-design.md).

## Not in this build

- The Go MCP fallback (`opencode-mem mcp`): the TypeScript server is the only MCP
  path.
- Embeddings: search is SQLite FTS5, and relations are judged by the agent.
