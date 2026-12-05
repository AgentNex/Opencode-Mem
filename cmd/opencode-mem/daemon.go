package main

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/cloud"
	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/daemon"
	"github.com/gentleman-programming/opencode-mem/internal/store"
	opencode-memsync "github.com/gentleman-programming/opencode-mem/internal/sync"
)

func newDaemonCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Manage the background memory server",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newDaemonStartCmd(), newDaemonStopCmd(), newDaemonStatusCmd())
	return cmd
}

func newDaemonStartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "start",
		Short: "Start the memory server in the background",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			st, err := daemon.Start(cfg)
			if err != nil {
				return err
			}
			return emit(cmd, st, func() error {
				writeDaemonStatus(cmd.OutOrStdout(), st)
				return nil
			})
		}),
	}
}

func newDaemonStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Stop the background memory server",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			was, _ := daemon.StatusOf(cfg)
			if err := daemon.Stop(cfg); err != nil {
				return err
			}
			st, err := daemon.StatusOf(cfg)
			if err != nil {
				return err
			}
			return emit(cmd, st, func() error {
				if was.Running {
					fmt.Fprintln(cmd.OutOrStdout(), "daemon stopped")
				} else {
					fmt.Fprintln(cmd.OutOrStdout(), "daemon not running")
				}
				return nil
			})
		}),
	}
}

func newDaemonStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show whether the memory server is running",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			st, err := daemon.StatusOf(cfg)
			if err != nil {
				return err
			}
			return emit(cmd, st, func() error {
				writeDaemonStatus(cmd.OutOrStdout(), st)
				return nil
			})
		}),
	}
}

// startAutosync launches the daemon's background replication loop when at
// least one remote is enrolled. It returns immediately; the loop stops with ctx.
func startAutosync(ctx context.Context, st *store.Store, cfg config.Config) {
	remotes, err := cloud.LoadRemotes(cfg.RemotesPath)
	if err != nil || len(remotes) == 0 {
		return
	}
	go opencode-memsync.Auto(ctx, st, remotes)
}

// writeDaemonStatus renders a daemon status for humans.
func writeDaemonStatus(w io.Writer, st daemon.Status) {
	if !st.Running {
		fmt.Fprintln(w, "daemon: not running")
		return
	}
	fmt.Fprintf(w, "daemon: running (pid %d)\n", st.PID)
	if st.URL != "" {
		fmt.Fprintf(w, "  url:    %s\n", st.URL)
	}
	if st.Uptime != "" {
		fmt.Fprintf(w, "  uptime: %s\n", st.Uptime)
	}
	if st.DBSize != "" {
		fmt.Fprintf(w, "  db:     %s\n", st.DBSize)
	}
}
