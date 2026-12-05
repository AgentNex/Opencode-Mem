package main

import (
	"fmt"

	"github.com/spf13/cobra"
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
