#!/bin/sh
# Build Opencode-Mem on Termux: the Go CLI, the TypeScript MCP server, and a smoke
# test of init + doctor against a throwaway data directory.
#
# Idempotent: safe to re-run. CGO is disabled because Termux's Go defaults to
# cgo enabled and Opencode-Mem uses the pure-Go modernc.org/sqlite driver.
set -eu

# Always work from the repository root, however the script was invoked.
cd "$(dirname "$0")/.."

for cmd in go node npm; do
	if ! command -v "$cmd" >/dev/null 2>&1; then
		echo "build-termux: missing required command: $cmd" >&2
		echo "build-termux: on Termux run: pkg install golang nodejs" >&2
		exit 1
	fi
done

mkdir -p bin

echo "==> building bin/opencode-mem (CGO_ENABLED=0)"
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/opencode-mem ./cmd/opencode-mem

echo "==> building the MCP server (mcp/dist)"
(
	cd mcp
	npm ci
	npm run build
)

echo "==> checking opencode-mem init and doctor"
OPENCODE_MEM_DATA_DIR=$(mktemp -d)
export OPENCODE_MEM_DATA_DIR
trap 'rm -rf "$OPENCODE_MEM_DATA_DIR"' EXIT

bin/opencode-mem init
bin/opencode-mem doctor

echo "==> build complete: bin/opencode-mem and mcp/dist/src/index.js"
