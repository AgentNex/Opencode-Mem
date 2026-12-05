# Connecting an agent to Opencode-Mem over MCP

Opencode-Mem ships a stdio MCP server in `mcp/` (`opencode-mem-mcp`). Agents call its
`mem_*` tools, and the server talks to the Opencode-Mem backend for them: the Go CLI
by default, or the local HTTP API when `OPENCODE_MEM_URL` is set.

## Install (Termux)

```sh
pkg install golang sqlite nodejs
git clone <repo> ~/opencode-mem && cd ~/opencode-mem
go build -trimpath -ldflags "-s -w" -o bin/opencode-mem ./cmd/opencode-mem
cd mcp && npm ci && npm run build
```

`npm run build` writes the server to `mcp/dist/src/index.js`. The CLI binary is
`bin/opencode-mem`; either put it on `PATH` or point `OPENCODE_MEM_BIN` at it.

## Configure your MCP client

Add an `opencode-mem` entry to the client's `mcpServers` config:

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

Use absolute paths: MCP clients often start the server from a different
working directory.

## Environment

| Variable | Default | Meaning |
| --- | --- | --- |
| `OPENCODE_MEM_BIN` | `opencode-mem` | Path to the Opencode-Mem CLI the server spawns |
| `OPENCODE_MEM_URL` | unset | When set, use the local HTTP API at this base URL instead of spawning the CLI |
| `OPENCODE_MEM_TOKEN` | unset | Bearer token for the HTTP API (read from `$DATA_DIR/token` by the server) |

### CLI mode (default)

The server runs `opencode-mem <command> --json` per tool call and reads the
`{"ok":true,"data":...}` / `{"ok":false,"error":{...}}` envelope. Each call
resolves the project from the server's working directory unless the tool takes
a `project` argument, so set the MCP server's cwd (or `OPENCODE_MEM_BIN`) with that in
mind.

### HTTP mode

If a daemon or `opencode-mem serve` is running, point the server at it. `$DATA_DIR`
is `$OPENCODE_MEM_DATA_DIR`, else `$XDG_DATA_HOME/opencode-mem`, else
`~/.local/share/opencode-mem`:

```sh
DATA_DIR="${OPENCODE_MEM_DATA_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/opencode-mem}"
opencode-mem daemon start          # writes $DATA_DIR/server.json with the URL
export OPENCODE_MEM_URL="http://127.0.0.1:<port>"
export OPENCODE_MEM_TOKEN="$(cat "$DATA_DIR/token")"
```

HTTP mode avoids spawning a process per tool call. The envelope and tool
results are the same as in CLI mode.

## Tools

- Memory: `mem_save`, `mem_search`, `mem_context`, `mem_get_observation`,
  `mem_update`, `mem_delete`, `mem_pin`, `mem_unpin`
- Prompts: `mem_save_prompt`, `mem_search_prompts`
- Sessions: `mem_session_start`, `mem_session_end`, `mem_session_summary`
- Diagnostics: `mem_stats`, `mem_list_projects`, `mem_doctor`
- Relations: `mem_judge`, `mem_compare`, `mem_suggest_topic_key`

`mem_judge` and `mem_compare` persist a verdict the agent already reached
(`related`, `compatible`, `scoped`, `supersedes`, `conflicts_with`,
`not_conflict`); no model runs inside Opencode-Mem.

## Troubleshooting

- `spawn_error`: `OPENCODE_MEM_BIN` is wrong or the binary is not executable.
- `invalid_output`: the CLI printed something other than the JSON envelope; run
  the same command with `--json` in a terminal to see it.
- HTTP `401`: set `OPENCODE_MEM_TOKEN` to the token in `$DATA_DIR/token`.
- `mem_doctor` reports the store's schema, integrity and FTS status.
