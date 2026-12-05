package main

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/store"
)

func newSearchCmd() *cobra.Command {
	var projectFlag, typ, scope string
	var limit, offset int
	var allScopes bool
	cmd := &cobra.Command{
		Use:   "search [query]",
		Short: "Search memories",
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
			hits, total, err := st.SearchObservations(cmd.Context(), store.SearchQuery{
				Text:      strings.Join(args, " "),
				Project:   proj,
				Type:      typ,
				Scope:     scope,
				Limit:     limit,
				Offset:    offset,
				AllScopes: allScopes || scope == "personal",
			})
			if err != nil {
				return err
			}
			return emit(cmd, listData(hits, total, limit, offset), func() error {
				return writeHits(cmd.OutOrStdout(), hits)
			})
		}),
	}
	cmd.Flags().StringVar(&projectFlag, "project", "", "project name (default: resolved from the working directory)")
	cmd.Flags().StringVar(&typ, "type", "", "only memories of this type")
	cmd.Flags().StringVar(&scope, "scope", "", "only memories in this scope")
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum number of hits")
	cmd.Flags().IntVar(&offset, "offset", 0, "number of hits to skip")
	cmd.Flags().BoolVar(&allScopes, "all-scopes", false, "include personal memories")
	return cmd
}
