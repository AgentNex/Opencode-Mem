#!/bin/sh
# Build Opencode-Mem on Termux: the Go CLI, the TypeScript MCP server, and a smoke
# test of init + doctor + project resolution against a throwaway data directory.
#
# Idempotent: safe to re-run. CGO is disabled because Termux's Go defaults to
# cgo enabled and Opencode-Mem uses the pure-Go modernc.org/sqlite driver.
set -eu

# Always work from the repository root, however the script was invoked.
cd "$(dirname "$0")/.."

for cmd in go node npm git; do
	if ! command -v "$cmd" >/dev/null 2>&1; then
		echo "build-termux: missing required command: $cmd" >&2
		echo "build-termux: on Termux run: pkg install golang nodejs git" >&2
		exit 1
	fi
done

mkdir -p bin

# Pin the target instead of relying on the Termux toolchain default: a
# GOOS=linux binary dies under Android seccomp (SIGSYS on faccessat2) as soon as
# Go calls exec.LookPath, which project resolution does.
echo "==> building bin/opencode-mem (GOOS=android GOARCH=arm64 CGO_ENABLED=0)"
GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/opencode-mem ./cmd/opencode-mem

echo "==> building the MCP server (mcp/dist)"
(
	cd mcp
	npm ci
	npm run build
)

echo "==> checking opencode-mem init and doctor"
OPENCODE_MEM_DATA_DIR=$(mktemp -d)
SMOKE_REPO=$(mktemp -d)
export OPENCODE_MEM_DATA_DIR
trap 'rm -rf "$OPENCODE_MEM_DATA_DIR" "$SMOKE_REPO"' EXIT

bin/opencode-mem init
bin/opencode-mem doctor

# Regression check for a GOOS=linux build: under Android seccomp,
# exec.LookPath dies with SIGSYS on faccessat2. init/doctor never resolve a
# project, so run a project-resolving command with no --project from inside a
# git repo with an origin.
echo "==> checking project resolution without --project (Android syscall safety)"
git init -q "$SMOKE_REPO"
git -C "$SMOKE_REPO" remote add origin https://example.com/fake/smoke-repo.git
BIN=$(pwd)/bin/opencode-mem
(
	cd "$SMOKE_REPO"
	"$BIN" --data-dir "$OPENCODE_MEM_DATA_DIR" stats
)

echo "==> build complete: bin/opencode-mem and mcp/dist/src/index.js"
