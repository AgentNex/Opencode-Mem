package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// promptSaved is the JSON result of prompt save.
type promptSaved struct {
	ID int64 `json:"id"`
}

func newPromptCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "prompt",
		Short: "Save and search user prompts",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newPromptSaveCmd(), newPromptSearchCmd())
	return cmd
}

func newPromptSaveCmd() *cobra.Command {
	var content, projectFlag, session string
	cmd := &cobra.Command{
		Use:   "save",
		Short: "Save a user prompt",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			if content == "" {
				return usagef("--content is required")
			}
			proj, err := resolveProject(cmd, projectFlag)
			if err != nil {
				return err
			}
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			sid := sessionID(session, proj)
			if err := ensureSession(st, cmd, sid, proj); err != nil {
				return err
			}
			id, err := st.SavePrompt(cmd.Context(), sid, proj, content)
			if err != nil {
				return err
			}
			data := promptSaved{ID: id}
			return emit(cmd, data, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "Saved prompt #%d\n", id)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&content, "content", "", "prompt text")
	cmd.Flags().StringVar(&projectFlag, "project", "", "project name (default: resolved from the working directory)")
	cmd.Flags().StringVar(&session, "session", "", "session id (default: OPENCODE_MEM_SESSION_ID or manual-save-<project>)")
	return cmd
}

func newPromptSearchCmd() *cobra.Command {
	var projectFlag string
	var limit int
	cmd := &cobra.Command{
		Use:   "search [query]",
		Short: "Search saved user prompts",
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
			prompts, err := st.SearchPrompts(cmd.Context(), strings.Join(args, " "), proj, limit)
			if err != nil {
				return err
			}
			if prompts == nil {
				prompts = []store.Prompt{}
			}
			return emit(cmd, listData(prompts, len(prompts), limit, 0), func() error {
				for _, p := range prompts {
					name := p.Project
					if name == "" {
						name = "global"
					}
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), "#%d  %s  (%s)\n", p.ID, firstLine(p.Content), name); err != nil {
						return err
					}
				}
				return nil
			})
		}),
	}
	cmd.Flags().StringVar(&projectFlag, "project", "", "project name (default: resolved from the working directory)")
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum number of prompts")
	return cmd
}

// firstLine collapses a prompt to one line for list output.
func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
