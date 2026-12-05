package main

import (
	"fmt"
	"io"
	"sort"

	"github.com/spf13/cobra"
)

func newStatsCmd() *cobra.Command {
	var projectFlag string
	cmd := &cobra.Command{
		Use:   "stats",
		Short: "Count memories by type, project and scope",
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

			stats, err := st.Stats(cmd.Context(), proj)
			if err != nil {
				return err
			}
			return emit(cmd, stats, func() error {
				out := cmd.OutOrStdout()
				fmt.Fprintf(out, "total: %d  live: %d  deleted: %d  pinned: %d  needs review: %d\n",
					stats.Total, stats.Live, stats.Deleted, stats.Pinned, stats.NeedsReview)
				writeCounts(out, "type", stats.ByType)
				writeCounts(out, "scope", stats.ByScope)
				return nil
			})
		}),
	}
	cmd.Flags().StringVar(&projectFlag, "project", "", "project name (default: resolved from the working directory)")
	return cmd
}

// writeCounts renders one grouped count section, keys sorted.
func writeCounts(out io.Writer, label string, counts map[string]int) {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(out, "%s %s: %d\n", label, k, counts[k])
	}
}
