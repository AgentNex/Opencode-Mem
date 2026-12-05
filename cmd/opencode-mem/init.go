package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// initData describes the paths init created.
type initData struct {
	DataDir  string `json:"data_dir"`
	Database string `json:"database"`
}

func newInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Create the data directory and database",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			if err := cfg.EnsureDir(); err != nil {
				return err
			}
			st, err := store.Open(cfg)
			if err != nil {
				return err
			}
			defer st.Close()

			data := initData{DataDir: cfg.DataDir, Database: cfg.DBPath}
			return emit(cmd, data, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "Initialized opencode-mem in %s\n", cfg.DataDir)
				return err
			})
		}),
	}
}
