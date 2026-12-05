package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/server"
	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// serverInfo is the discovery file written to $DATA_DIR/server.json so the
// daemon and MCP clients can find the running API.
type serverInfo struct {
	URL       string `json:"url"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

func newServeCmd() *cobra.Command {
	var addr string
	var foreground bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the local HTTP memory API",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			if err := loopbackAddr(addr); err != nil {
				return err
			}
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			st, err := store.Open(cfg)
			if err != nil {
				return err
			}
			defer st.Close()

			ln, err := net.Listen("tcp", addr)
			if err != nil {
				return fmt.Errorf("listen on %s: %w", addr, err)
			}
			info := serverInfo{
				URL:       "http://" + ln.Addr().String(),
				PID:       os.Getpid(),
				StartedAt: time.Now().UTC().Format(time.RFC3339),
			}
			if err := writeServerInfo(cfg.ServerInfoPath, info); err != nil {
				ln.Close()
				return err
			}
			defer os.Remove(cfg.ServerInfoPath)

			srv := &http.Server{Handler: server.New(cfg, st)}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			startAutosync(ctx, st, cfg)

			// --foreground selects attached mode; detached mode is owned by
			// `opencode-mem daemon`, which launches this command in the background.
			fmt.Fprintf(cmd.OutOrStdout(), "opencode-mem serve listening on %s\n", info.URL)
			return runServer(ctx, srv, ln, 5*time.Second)
		}),
	}
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1:0", "listen address (loopback only)")
	cmd.Flags().BoolVar(&foreground, "foreground", false, "run attached to the terminal")
	return cmd
}

// runServer serves srv on ln until ctx is cancelled or the server stops on its
// own. On cancellation it calls Shutdown synchronously and waits for both the
// shutdown and Serve to finish, so in-flight requests are drained before the
// caller's deferred cleanup (closing the store) runs.
func runServer(ctx context.Context, srv *http.Server, ln net.Listener, shutdownTimeout time.Duration) error {
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		return ignoreServerClosed(err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	shutdownErr := srv.Shutdown(shutdownCtx)

	// Shutdown closes the listener, so Serve returns ErrServerClosed; wait for
	// that result so the caller returns only after draining.
	serveResult := <-serveErr
	if shutdownErr != nil {
		return fmt.Errorf("shutdown: %w", shutdownErr)
	}
	return ignoreServerClosed(serveResult)
}

// ignoreServerClosed treats a normal server stop as success.
func ignoreServerClosed(err error) error {
	if err == nil || errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// loopbackAddr rejects any listen address that is not loopback, so the API is
// never exposed beyond the local machine.
func loopbackAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return usagef("invalid --addr %q: %v", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return usagef("--addr must be a loopback address, got %q", addr)
	}
	return nil
}

// writeServerInfo writes the discovery document atomically: a temp file in the
// same directory is flushed and renamed over the target, so a reader never sees
// a half-written server.json.
func writeServerInfo(path string, info serverInfo) error {
	data, err := json.Marshal(info)
	if err != nil {
		return fmt.Errorf("encode server info: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(path), ".server-*.json")
	if err != nil {
		return fmt.Errorf("create server info: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write server info: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod server info: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close server info: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("publish server info: %w", err)
	}
	return nil
}
