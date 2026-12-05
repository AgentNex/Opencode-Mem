package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

// version is the CLI version; it can be overridden at build time with
// -ldflags "-X main.version=...".
var version = "1.0.0"

// usageError marks an error as a usage error, which main maps to exit code 2.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

func usagef(format string, args ...any) error {
	return usageError{fmt.Errorf(format, args...)}
}

// Execute runs the opencode-mem command tree and returns its error, if any.
func Execute() error {
	return newRootCmd().Execute()
}

// newRootCmd builds the opencode-mem command tree.
func newRootCmd() *cobra.Command {
	var dataDir string
	cmd := &cobra.Command{
		Use:           "opencode-mem",
		Short:         "Local-first memory for AI coding agents",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usagef("unknown command %q", args[0])
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if dataDir != "" {
				if err := os.Setenv("OPENCODE_MEM_DATA_DIR", dataDir); err != nil {
					return fmt.Errorf("set data directory: %w", err)
				}
			}
			return nil
		},
	}
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		ue := usageError{err}
		writePreRunError(c, ue)
		return ue
	})
	cmd.PersistentFlags().StringVar(&dataDir, "data-dir", "", "data directory (overrides OPENCODE_MEM_DATA_DIR)")
	cmd.PersistentFlags().Bool("json", false, "print the JSON envelope instead of human output")
	cmd.AddCommand(
		newInitCmd(),
		newSaveCmd(),
		newSearchCmd(),
		newContextCmd(),
		newGetCmd(),
		newTimelineCmd(),
		newUpdateCmd(),
		newDeleteCmd(),
		newPinCmd(),
		newUnpinCmd(),
		newSessionCmd(),
		newPromptCmd(),
		newProjectsCmd(),
		newStatsCmd(),
		newDoctorCmd(),
		newSuggestTopicKeyCmd(),
		newJudgeCmd(),
		newCompareCmd(),
		newServeCmd(),
		newDaemonCmd(),
		newTUICmd(),
		newBackupCmd(),
		newRestoreCmd(),
		newExportCmd(),
		newImportCmd(),
		newSyncCmd(),
		newRemoteCmd(),
		newCloudCmd(),
	)
	wrapArgs(cmd)
	return cmd
}
