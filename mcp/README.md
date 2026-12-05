# opencode-mem-mcp

MCP server for [Opencode-Mem](https://github.com/AgentNex/Opencode-Mem) — local-first
persistent memory for AI coding agents.

It exposes the `mem_*` tools (save, search, context, sessions, prompts, relations,
stats, doctor) over stdio. It is a thin bridge: each tool call runs the
`opencode-mem` CLI with `--json`, or calls the local HTTP API when `OPENCODE_MEM_URL`
is set. No native modules, no bundler.

## Requirements

- Node.js >= 24
- The `opencode-mem` CLI on `PATH` (or set `OPENCODE_MEM_BIN`)

Install the CLI:

```sh
curl -fsSL https://raw.githubusercontent.com/AgentNex/Opencode-Mem/main/install.sh | sh
```

## Configure

CLI mode (default):

```json
{
  "mcpServers": {
    "opencode-mem": {
      "command": "npx",
      "args": ["-y", "opencode-mem-mcp"],
      "env": { "OPENCODE_MEM_BIN": "/path/to/opencode-mem" }
    }
  }
}
```

HTTP mode (run `opencode-mem serve` or `opencode-mem daemon start` first):

```json
{
  "mcpServers": {
    "opencode-mem": {
      "command": "npx",
      "args": ["-y", "opencode-mem-mcp"],
      "env": {
        "OPENCODE_MEM_URL": "http://127.0.0.1:7437",
        "OPENCODE_MEM_TOKEN": "<token from $DATA_DIR/token>"
      }
    }
  }
}
```

| Variable | Default | Meaning |
| --- | --- | --- |
| `OPENCODE_MEM_BIN` | `opencode-mem` | CLI to spawn in CLI mode |
| `OPENCODE_MEM_URL` | unset | Use this HTTP API instead |
| `OPENCODE_MEM_TOKEN` | unset | Bearer token for the HTTP API |

## Tools

`mem_save`, `mem_search`, `mem_context`, `mem_get_observation`, `mem_update`,
`mem_delete`, `mem_pin`, `mem_unpin`, `mem_save_prompt`, `mem_search_prompts`,
`mem_session_start`, `mem_session_end`, `mem_session_summary`, `mem_stats`,
`mem_list_projects`, `mem_judge`, `mem_compare`, `mem_suggest_topic_key`,
`mem_doctor`.

## License

MIT
