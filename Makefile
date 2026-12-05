# Makefile for Opencode-Mem. Termux's Go defaults to cgo enabled, so every Go
# invocation forces CGO_ENABLED=0 and uses the pure-Go SQLite driver.

GO ?= go
LDFLAGS := -s -w

.PHONY: build test mcp tidy clean termux

# Build the CLI into bin/opencode-mem.
build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/opencode-mem ./cmd/opencode-mem

# Run the Go test suite.
test:
	CGO_ENABLED=0 $(GO) test ./...

# Install MCP dependencies from the lockfile and compile the TypeScript server.
mcp:
	cd mcp && npm ci && npm run build

# Reconcile go.mod/go.sum with the imports in the source tree.
tidy:
	CGO_ENABLED=0 $(GO) mod tidy

# Remove build output only; installed dependencies (mcp/node_modules) stay.
clean:
	rm -rf bin mcp/dist

# Full end-to-end Termux build and smoke test.
termux:
	./scripts/build-termux.sh
