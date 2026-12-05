package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

// relationData is the JSON result of judge and compare.
type relationData struct {
	ID int64 `json:"id"`
}

func newJudgeCmd() *cobra.Command   { return newRelationCmd("judge", "") }
func newCompareCmd() *cobra.Command { return newRelationCmd("compare", "related") }

// newRelationCmd builds judge (relation required) and compare (relation
// defaults to related). Both persist a verdict the agent already reached.
func newRelationCmd(use, defaultRelation string) *cobra.Command {
	var source, target int64
	var relation string
	var confidence float64
	cmd := &cobra.Command{
		Use:   use,
		Short: "Record how two memories relate",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			if source <= 0 {
				return usagef("--source-id is required")
			}
			if target <= 0 {
				return usagef("--target-id is required")
			}
			if relation == "" {
				relation = defaultRelation
			}
			if relation == "" {
				return usagef("--relation is required")
			}
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			id, err := st.Judge(cmd.Context(), source, target, relation, confidence)
			if err != nil {
				return err
			}
			data := relationData{ID: id}
			return emit(cmd, data, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "Recorded relation #%d: #%d %s #%d\n", id, source, relation, target)
				return err
			})
		}),
	}
	cmd.Flags().Int64Var(&source, "source-id", 0, "source observation id")
	cmd.Flags().Int64Var(&target, "target-id", 0, "target observation id")
	cmd.Flags().StringVar(&relation, "relation", "", "relation (related, compatible, scoped, supersedes, conflicts_with, not_conflict)")
	cmd.Flags().Float64Var(&confidence, "confidence", 1.0, "confidence in the verdict, 0..1")
	return cmd
}
