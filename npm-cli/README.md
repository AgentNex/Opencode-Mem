# @agentnex/opencode-mem

Installs the [Opencode-Mem](https://github.com/AgentNex/Opencode-Mem) CLI through npm:
local-first persistent memory for AI coding agents.

On install it downloads the matching release binary for your platform from GitHub
Releases, verifies its SHA-256 against the published `checksums.txt`, and exposes it as
the `opencode-mem` command.

```sh
npm install -g @agentnex/opencode-mem
opencode-mem --version
```

Termux/Android ARM64 gets the `android/arm64` build automatically (a `linux` Go binary
dies under Android's seccomp filter). Supported: linux and darwin on arm64/amd64, and
Android/Termux on arm64.

npm 12 blocks package install scripts by default; the `postinstall` download is optional
because the command downloads the binary on first run. To pre-download during install:

```sh
npm install -g --allow-scripts=@agentnex/opencode-mem @agentnex/opencode-mem
```

| Variable | Meaning |
| --- | --- |
| `OPENCODE_MEM_VERSION` | Release to install (default: this package's version, e.g. `v1.0.1`) |
| `OPENCODE_MEM_BIN` | Use an existing CLI instead of downloading |
| `OPENCODE_MEM_CACHE_DIR` | Where the binary is cached (default `~/.cache/opencode-mem`) |
| `OPENCODE_MEM_SKIP_DOWNLOAD` | Skip the download (then `OPENCODE_MEM_BIN` must be set) |

The MCP server is a separate package: [`opencode-mem-mcp`](https://www.npmjs.com/package/opencode-mem-mcp).

## License

MIT
