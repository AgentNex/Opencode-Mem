package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/store"
)

func newProjectsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "projects",
		Short: "List known projects",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			stats, err := st.Stats(cmd.Context(), "")
			if err != nil {
				return err
			}
			projects := stats.Projects
			if projects == nil {
				projects = []store.ProjectCount{}
			}
			return emit(cmd, listData(projects, len(projects), len(projects), 0), func() error {
				for _, p := range projects {
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s  %d\n", p.Project, p.Count); err != nil {
						return err
					}
				}
				return nil
			})
		}),
	}
}
