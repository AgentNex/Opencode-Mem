package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

// pinData is the JSON result of pin and unpin.
type pinData struct {
	ID     int64 `json:"id"`
	Pinned bool  `json:"pinned"`
}

func newPinCmd() *cobra.Command   { return newPinLikeCmd("pin", true) }
func newUnpinCmd() *cobra.Command { return newPinLikeCmd("unpin", false) }

func newPinLikeCmd(use string, pinned bool) *cobra.Command {
	short := "Stop pinning a memory"
	if pinned {
		short = "Keep a memory at the top of context"
	}
	return &cobra.Command{
		Use:   use + " <id>",
		Short: short,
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

			if err := st.SetPinned(cmd.Context(), id, pinned); err != nil {
				return err
			}
			data := pinData{ID: id, Pinned: pinned}
			return emit(cmd, data, func() error {
				verb := "Unpinned"
				if pinned {
					verb = "Pinned"
				}
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s #%d\n", verb, id)
				return err
			})
		}),
	}
}
