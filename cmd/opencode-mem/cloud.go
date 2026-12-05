package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/cloud"
	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/server"
	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// defaultCloudAddr keeps the sync server on loopback unless it is deliberately
// exposed with --addr.
const defaultCloudAddr = "127.0.0.1:8787"

// newCloudCmd builds `opencode-mem cloud`: running a self-hosted sync server and
// enrolling it as a remote.
func newCloudCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cloud",
		Short: "Run or join a self-hosted sync server",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newCloudServeCmd(), newCloudEnrollCmd())
	return cmd
}

func newCloudServeCmd() *cobra.Command {
	var addr, dbPath, token string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve a store over HTTP for sync",
		Long: "Serve a store over HTTP for sync. Every route except /health requires the bearer\n" +
			"token. The server listens on loopback unless --addr says otherwise.",
		Args: noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			if dbPath != "" {
				cfg.DBPath = dbPath
				cfg.DataDir = filepath.Dir(dbPath)
				// Keep the token beside the database it protects rather than at
				// the default data directory.
				cfg.TokenPath = filepath.Join(cfg.DataDir, "token")
			}
			st, err := store.Open(cfg)
			if err != nil {
				return err
			}
			defer st.Close()

			if token == "" {
				token, err = server.LoadOrCreateToken(cfg.TokenPath)
				if err != nil {
					return err
				}
			}

			ln, err := net.Listen("tcp", addr)
			if err != nil {
				return fmt.Errorf("listen on %s: %w", addr, err)
			}
			srv := &http.Server{
				Handler:           cloud.Handler(st, token),
				ReadHeaderTimeout: 10 * time.Second,
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			serveErr := make(chan error, 1)
			go func() { serveErr <- srv.Serve(ln) }()
			fmt.Fprintf(cmd.ErrOrStderr(), "opencode-mem cloud listening on http://%s\n", ln.Addr())

			select {
			case err := <-serveErr:
				if errors.Is(err, http.ErrServerClosed) {
					return nil
				}
				return err
			case <-ctx.Done():
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				return srv.Shutdown(shutdownCtx)
			}
		}),
	}
	cmd.Flags().StringVar(&addr, "addr", defaultCloudAddr, "listen address (loopback by default)")
	cmd.Flags().StringVar(&dbPath, "db", "", "database path (defaults to the configured data directory)")
	cmd.Flags().StringVar(&token, "token", "", "bearer token (defaults to the stored server token, created if missing)")
	return cmd
}

func newCloudEnrollCmd() *cobra.Command {
	var name, token string
	cmd := &cobra.Command{
		Use:   "enroll <url>",
		Short: "Verify a sync server and save it as a remote",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usagef("expected the URL of the sync server")
			}
			return nil
		},
		RunE: command(func(cmd *cobra.Command, args []string) error {
			if token == "" {
				return usagef("enroll needs the server's bearer token (--token)")
			}
			url := strings.TrimSuffix(args[0], "/")

			client := &http.Client{Timeout: 10 * time.Second}
			if err := checkHealth(client, url); err != nil {
				return err
			}
			if err := checkToken(client, url, token); err != nil {
				return err
			}

			remotes, path, err := loadRemotes()
			if err != nil {
				return err
			}
			remotes, err = cloud.AddRemote(remotes, cloud.Remote{Name: name, URL: url, Token: token})
			if err != nil {
				return usagef("%v", err)
			}
			if err := cloud.SaveRemotes(path, remotes); err != nil {
				return err
			}
			view := remoteView{Name: name, URL: url}
			return emit(cmd, view, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "enrolled %s at %s\n", view.Name, view.URL)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&name, "name", "origin", "remote name to save the server under")
	cmd.Flags().StringVar(&token, "token", "", "bearer token for the server")
	return cmd
}

// checkHealth verifies the server is up. /health is the one public route.
func checkHealth(client *http.Client, url string) error {
	resp, err := client.Get(url + "/health")
	if err != nil {
		return fmt.Errorf("reach %s: %w", url, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s/health returned %s", url, resp.Status)
	}
	return nil
}

// checkToken verifies the bearer token with an authenticated request, since
// /health does not require one.
func checkToken(client *http.Client, url, token string) error {
	req, err := http.NewRequest(http.MethodGet, url+"/sync/pull?since=0", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("reach %s: %w", url, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return fmt.Errorf("%s rejected the token", url)
	default:
		return fmt.Errorf("%s/sync/pull returned %s", url, resp.Status)
	}
}
