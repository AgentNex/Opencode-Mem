package main

import (
	"fmt"

	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/store"
	"github.com/spf13/cobra"
)

// backupData describes the snapshot a backup wrote.
type backupData struct {
	Database string `json:"database"`
	Path     string `json:"path"`
}

// restoreData describes the restore that ran and where the previous database
// was kept.
type restoreData struct {
	Database string `json:"database"`
	From     string `json:"from"`
	Snapshot string `json:"snapshot"`
}

// pathArg resolves a file argument given either positionally or by flag. Giving
// both forms with different values is ambiguous and refused.
func pathArg(flagValue, flagName string, args []string, noun string) (string, error) {
	if len(args) == 1 {
		if flagValue != "" && flagValue != args[0] {
			return "", usagef("%s path given both positionally and with --%s", noun, flagName)
		}
		return args[0], nil
	}
	if flagValue != "" {
		return flagValue, nil
	}
	return "", usagef("%s path is required (positional or --%s)", noun, flagName)
}

// newBackupCmd writes a consistent snapshot of the memory database to a file.
func newBackupCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "backup [path]",
		Short: "Write a consistent snapshot of the memory database",
		Args:  cobra.MaximumNArgs(1),
		RunE: command(func(cmd *cobra.Command, args []string) error {
			path, err := pathArg(out, "out", args, "backup")
			if err != nil {
				return err
			}
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			s, err := store.Open(cfg)
			if err != nil {
				return err
			}
			defer s.Close()

			if err := s.Backup(cmd.Context(), path); err != nil {
				return err
			}
			return emit(cmd, backupData{Database: cfg.DBPath, Path: path}, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "backed up %s to %s\n", cfg.DBPath, path)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&out, "out", "", "backup file to write (instead of the positional path)")
	return cmd
}

// newRestoreCmd replaces the memory database contents from a backup file.
func newRestoreCmd() *cobra.Command {
	var from string
	cmd := &cobra.Command{
		Use:   "restore [path]",
		Short: "Restore the memory database from a backup file",
		Args:  cobra.MaximumNArgs(1),
		RunE: command(func(cmd *cobra.Command, args []string) error {
			path, err := pathArg(from, "from", args, "restore")
			if err != nil {
				return err
			}
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			s, err := store.Open(cfg)
			if err != nil {
				return err
			}
			defer s.Close()

			if err := s.Restore(cmd.Context(), path); err != nil {
				return err
			}
			snapshot := store.PreRestoreSnapshotPath(cfg)
			return emit(cmd, restoreData{Database: cfg.DBPath, From: path, Snapshot: snapshot}, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "restored %s from %s (previous database saved to %s)\n", cfg.DBPath, path, snapshot)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&from, "from", "", "backup file to restore (instead of the positional path)")
	return cmd
}
