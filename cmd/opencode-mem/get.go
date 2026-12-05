package main

import (
	"github.com/spf13/cobra"
)

func newGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "Show one memory with its versions and relations",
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

			detail, err := st.GetObservation(cmd.Context(), id)
			if err != nil {
				return err
			}
			return emit(cmd, detail, func() error {
				return writeDetail(cmd.OutOrStdout(), detail)
			})
		}),
	}
}
