package main

import (
	"github.com/spf13/cobra"
)

func newTimelineCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "timeline <id>",
		Short: "Show the memories around one memory in its session",
		RunE: command(func(cmd *cobra.Command, args []string) error {
			id, err := idArg(args)
			if err != nil {
				return err
			}
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			hits, err := st.Timeline(cmd.Context(), id)
			if err != nil {
				return err
			}
			return emit(cmd, listData(hits, len(hits), len(hits), 0), func() error {
				return writeHits(cmd.OutOrStdout(), hits)
			})
		}),
	}
}
