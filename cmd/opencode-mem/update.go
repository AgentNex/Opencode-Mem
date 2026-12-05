package main

import (
	"github.com/spf13/cobra"
)

func newUpdateCmd() *cobra.Command {
	var title, content string
	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Replace a memory's title and content",
		RunE: command(func(cmd *cobra.Command, args []string) error {
			id, err := idArg(args)
			if err != nil {
				return err
			}
			if title == "" && content == "" {
				return usagef("at least one of --title or --content is required")
			}
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			if title == "" || content == "" {
				current, err := st.GetObservation(cmd.Context(), id)
				if err != nil {
					return err
				}
				if title == "" {
					title = current.Title
				}
				if content == "" {
					content = current.Content
				}
			}
			detail, err := st.UpdateObservation(cmd.Context(), id, title, content)
			if err != nil {
				return err
			}
			return emit(cmd, detail, func() error {
				return writeDetail(cmd.OutOrStdout(), detail)
			})
		}),
	}
	cmd.Flags().StringVar(&title, "title", "", "new title")
	cmd.Flags().StringVar(&content, "content", "", "new content")
	return cmd
}
