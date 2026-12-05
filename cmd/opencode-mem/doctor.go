package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

func newDoctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check database integrity, full-text indexes and schema",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			report, err := st.Doctor(cmd.Context())
			if err != nil {
				return err
			}
			if err := emit(cmd, report, func() error {
				out := cmd.OutOrStdout()
				status := "ok"
				if !report.OK {
					status = "problems found"
				}
				fmt.Fprintf(out, "doctor: %s (schema %d, integrity %s, fts %v)\n",
					status, report.SchemaVersion, report.Integrity, report.FTSOK)
				for _, p := range report.Problems {
					fmt.Fprintf(out, "  - %s\n", p)
				}
				return nil
			}); err != nil {
				return err
			}
			if !report.OK {
				// The report was already written; signal the failure through
				// the exit code without printing a second JSON document.
				return reportedError{fmt.Errorf("doctor found %d problem(s)", len(report.Problems))}
			}
			return nil
		}),
	}
}
