package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/cloud"
	"github.com/gentleman-programming/opencode-mem/internal/store"
	opencode-memsync "github.com/gentleman-programming/opencode-mem/internal/sync"
)

// newExportCmd writes the chunked JSONL snapshot that sync and git-backed
// backups move between stores.
func newExportCmd() *cobra.Command {
	var outDir string
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Write a chunked JSONL snapshot of pending changes",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			if outDir == "" {
				return usagef("--out is required")
			}
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			manifest, err := st.Export(cmd.Context(), outDir)
			if err != nil {
				return err
			}
			return emit(cmd, manifest, func() error {
				fmt.Fprintf(cmd.OutOrStdout(), "exported %d chunk(s) to %s\n", len(manifest.Chunks), outDir)
				return nil
			})
		}),
	}
	cmd.Flags().StringVar(&outDir, "out", "", "directory to write manifest.json and chunks/ into")
	return cmd
}

// newImportCmd replays an export directory written by `opencode-mem export`.
func newImportCmd() *cobra.Command {
	var from string
	cmd := &cobra.Command{
		Use:   "import",
		Short: "Replay an exported snapshot into this store",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			if from == "" {
				return usagef("--from is required")
			}
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			result, err := st.Import(cmd.Context(), from)
			if err != nil {
				return err
			}
			return emit(cmd, result, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(),
					"imported %d chunk(s): %d row(s) upserted, %d deleted, %d skipped, %d conflict(s)\n",
					result.ChunksApplied, result.RowsUpserted, result.RowsDeleted, result.ChunksSkipped, result.Conflicts)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&from, "from", "", "export directory to import (manifest.json plus chunks/)")
	return cmd
}

// newSyncCmd builds `opencode-mem sync`, the replication commands for the remotes
// named in remotes.json.
func newSyncCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Push and pull memory with a sync remote",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(
		newSyncTransferCmd(
			"push",
			"Upload pending changes to a remote",
			"Push uploads this store's pending journal to one remote.\n\n"+
				"A push acknowledges mutations for the whole store, so it has a single target:\n"+
				"when more than one remote is configured, --remote <name> is required.",
			"pushed", opencode-memsync.Push,
		),
		newSyncTransferCmd(
			"pull",
			"Import changes from a remote",
			"Pull imports the journal of one remote since the last pull from it.\n\n"+
				"Each remote keeps its own pull cursor, but with more than one configured\n"+
				"--remote <name> selects which one to read.",
			"pulled", opencode-memsync.Pull,
		),
		newSyncStatusCmd(),
	)
	return cmd
}

// maxOneRemote validates the optional remote name status takes.
func maxOneRemote(cmd *cobra.Command, args []string) error {
	if len(args) > 1 {
		return usagef("expected at most one remote name")
	}
	return nil
}

// remoteArg returns the remote named on the command line, if any.
func remoteArg(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	return ""
}

// newSyncTransferCmd builds a push or pull command: they differ only in the
// transfer they run and the verb they print. --remote names the target; with a
// single configured remote it can be omitted.
func newSyncTransferCmd(use, short, long, verb string, transfer func(context.Context, *store.Store, cloud.Remote) error) *cobra.Command {
	var remote string
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Long:  long,
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			r, err := resolveRemote(remote)
			if err != nil {
				return err
			}
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			if err := transfer(cmd.Context(), st, r); err != nil {
				return err
			}
			view := syncActionView{Remote: r.Name, Action: verb}
			return emit(cmd, view, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s %s\n", verb, r.Name)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&remote, "remote", "", "remote to use (required when more than one is configured)")
	return cmd
}

// syncActionView is the JSON document of a completed push or pull.
type syncActionView struct {
	Remote string `json:"remote"`
	Action string `json:"action"`
}

// syncStatusView is the JSON document of one remote's replication state.
type syncStatusView struct {
	Remote      string `json:"remote"`
	State       string `json:"state"`
	LastSuccess string `json:"last_success,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	NextRetry   string `json:"next_retry,omitempty"`
}

func newSyncStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status [remote]",
		Short: "Show the replication state of each remote",
		Args:  maxOneRemote,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			names, err := statusRemoteNames(remoteArg(args))
			if err != nil {
				return err
			}
			views := make([]syncStatusView, 0, len(names))
			for _, name := range names {
				s, err := st.SyncStatus(cmd.Context(), name)
				if err != nil {
					return err
				}
				views = append(views, syncStatusView{
					Remote:      name,
					State:       s.State,
					LastSuccess: s.LastSuccess,
					LastError:   s.LastError,
					NextRetry:   s.NextRetry,
				})
			}
			return emit(cmd, listData(views, len(views), len(views), 0), func() error {
				for _, v := range views {
					if err := writeSyncStatus(cmd.OutOrStdout(), v); err != nil {
						return err
					}
				}
				return nil
			})
		}),
	}
}

// statusRemoteNames lists the remotes to report: the named one, or all.
func statusRemoteNames(name string) ([]string, error) {
	remotes, _, err := loadRemotes()
	if err != nil {
		return nil, err
	}
	if name != "" {
		for _, r := range remotes {
			if r.Name == name {
				return []string{name}, nil
			}
		}
		return nil, fmt.Errorf("no remote named %q", name)
	}
	if len(remotes) == 0 {
		return nil, fmt.Errorf("no remotes configured; add one with `opencode-mem remote add` or `opencode-mem cloud enroll`")
	}
	names := make([]string, 0, len(remotes))
	for _, r := range remotes {
		names = append(names, r.Name)
	}
	return names, nil
}

// resolveRemote picks the remote a transfer addresses: the named one, or the
// only configured one. A push acknowledges mutations globally, so it must have
// exactly one target.
func resolveRemote(name string) (cloud.Remote, error) {
	remotes, _, err := loadRemotes()
	if err != nil {
		return cloud.Remote{}, err
	}
	if name != "" {
		for _, r := range remotes {
			if r.Name == name {
				return r, nil
			}
		}
		return cloud.Remote{}, usagef("no remote named %q", name)
	}
	switch len(remotes) {
	case 0:
		return cloud.Remote{}, fmt.Errorf("no remotes configured; add one with `opencode-mem remote add` or `opencode-mem cloud enroll`")
	case 1:
		return remotes[0], nil
	default:
		names := make([]string, 0, len(remotes))
		for _, r := range remotes {
			names = append(names, r.Name)
		}
		return cloud.Remote{}, usagef("multiple remotes configured; choose one with --remote <name> (%s)", strings.Join(names, ", "))
	}
}

// writeSyncStatus renders one remote's replication state for humans.
func writeSyncStatus(w io.Writer, v syncStatusView) error {
	line := fmt.Sprintf("%s: %s", v.Remote, v.State)
	if v.LastSuccess != "" {
		line += "  last success " + v.LastSuccess
	}
	if v.NextRetry != "" {
		line += "  next retry " + v.NextRetry
	}
	if v.LastError != "" {
		line += "  error: " + v.LastError
	}
	_, err := fmt.Fprintln(w, line)
	return err
}
