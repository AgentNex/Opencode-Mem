package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/cloud"
	"github.com/gentleman-programming/opencode-mem/internal/config"
)

// newRemoteCmd builds `opencode-mem remote`, the management commands for the sync
// servers named in remotes.json.
func newRemoteCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remote",
		Short: "Manage sync remotes",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newRemoteAddCmd(), newRemoteListCmd(), newRemoteRemoveCmd())
	return cmd
}

// remoteView is a remote as it is safe to print: the token stays on disk.
type remoteView struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// remoteViews maps remotes to their token-free view.
func remoteViews(remotes []cloud.Remote) []remoteView {
	views := make([]remoteView, len(remotes))
	for i, r := range remotes {
		views[i] = remoteView{Name: r.Name, URL: r.URL}
	}
	return views
}

// loadRemotes reads remotes.json from the configured data directory and also
// returns its path for the caller to save back to.
func loadRemotes() ([]cloud.Remote, string, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, "", err
	}
	remotes, err := cloud.LoadRemotes(cfg.RemotesPath)
	if err != nil {
		return nil, "", err
	}
	return remotes, cfg.RemotesPath, nil
}

func newRemoteAddCmd() *cobra.Command {
	var token string
	cmd := &cobra.Command{
		Use:   "add <name> <url>",
		Short: "Add or update a sync remote",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 2 {
				return usagef("expected a remote name and URL")
			}
			return nil
		},
		RunE: command(func(cmd *cobra.Command, args []string) error {
			remotes, path, err := loadRemotes()
			if err != nil {
				return err
			}
			remotes, err = cloud.AddRemote(remotes, cloud.Remote{Name: args[0], URL: args[1], Token: token})
			if err != nil {
				return usagef("%v", err)
			}
			if err := cloud.SaveRemotes(path, remotes); err != nil {
				return err
			}
			saved := remoteView{Name: args[0], URL: args[1]}
			return emit(cmd, saved, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "added remote %s at %s\n", saved.Name, saved.URL)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&token, "token", "", "bearer token for the remote")
	return cmd
}

func newRemoteListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List configured sync remotes",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			remotes, _, err := loadRemotes()
			if err != nil {
				return err
			}
			views := remoteViews(remotes)
			return emit(cmd, listData(views, len(views), len(views), 0), func() error {
				for _, r := range views {
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s  %s\n", r.Name, r.URL); err != nil {
						return err
					}
				}
				return nil
			})
		}),
	}
}

func newRemoteRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a sync remote",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usagef("expected a remote name")
			}
			return nil
		},
		RunE: command(func(cmd *cobra.Command, args []string) error {
			remotes, path, err := loadRemotes()
			if err != nil {
				return err
			}
			remotes, ok := cloud.RemoveRemote(remotes, args[0])
			if !ok {
				return fmt.Errorf("no remote named %q", args[0])
			}
			if err := cloud.SaveRemotes(path, remotes); err != nil {
				return err
			}
			return emit(cmd, map[string]string{"removed": args[0]}, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "removed remote %s\n", args[0])
				return err
			})
		}),
	}
}
