package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

// deleteData is the JSON result of delete.
type deleteData struct {
	ID   int64 `json:"id"`
	Hard bool  `json:"hard"`
}

func newDeleteCmd() *cobra.Command {
	var hard bool
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a memory (soft by default)",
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

			if !hard {
				// Surface a missing id as not_found instead of a silent no-op.
				if _, err := st.GetObservation(cmd.Context(), id); err != nil {
					return err
				}
			}
			if err := st.DeleteObservation(cmd.Context(), id, hard); err != nil {
				return err
			}
			data := deleteData{ID: id, Hard: hard}
			return emit(cmd, data, func() error {
				verb := "Deleted"
				if hard {
					verb = "Permanently deleted"
				}
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s #%d\n", verb, id)
				return err
			})
		}),
	}
	cmd.Flags().BoolVar(&hard, "hard", false, "remove the row and its dependents instead of soft-deleting")
	return cmd
}
