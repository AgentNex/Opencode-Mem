package main

import (
	"github.com/spf13/cobra"
)

func newContextCmd() *cobra.Command {
	var projectFlag string
	var limit int
	cmd := &cobra.Command{
		Use:   "context",
		Short: "Show the memories worth loading right now",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			proj, err := resolveProject(cmd, projectFlag)
			if err != nil {
				return err
			}
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			if limit <= 0 {
				limit = 20
			}
			hits, err := st.Context(cmd.Context(), proj, limit)
			if err != nil {
				return err
			}
			return emit(cmd, listData(hits, len(hits), limit, 0), func() error {
				return writeHits(cmd.OutOrStdout(), hits)
			})
		}),
	}
	cmd.Flags().StringVar(&projectFlag, "project", "", "project name (default: resolved from the working directory)")
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum number of memories")
	return cmd
}
