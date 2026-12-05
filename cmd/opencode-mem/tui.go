package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/project"
	"github.com/gentleman-programming/opencode-mem/internal/store"
	"github.com/gentleman-programming/opencode-mem/internal/tui"
)

// newTUICmd builds the `opencode-mem tui` command: an interactive browser over the
// memory store, scoped to the project of the current directory.
func newTUICmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Browse memory interactively",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			st, err := store.Open(cfg)
			if err != nil {
				return err
			}
			defer st.Close()

			dir, err := os.Getwd()
			if err != nil {
				return err
			}
			proj, err := project.Resolve(dir)
			if err != nil {
				return err
			}
			return tui.Run(st, proj)
		},
	}
}
