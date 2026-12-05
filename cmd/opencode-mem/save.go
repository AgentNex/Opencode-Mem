package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/store"
)

func newSaveCmd() *cobra.Command {
	var title, typ, content, projectFlag, scope, topicKey, session string
	cmd := &cobra.Command{
		Use:   "save",
		Short: "Save a memory",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			if title == "" {
				return usagef("--title is required")
			}
			if typ == "" {
				return usagef("--type is required")
			}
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
			res, err := st.SaveObservation(cmd.Context(), store.SaveInput{
				SessionID: sid,
				Project:   proj,
				Type:      typ,
				Title:     title,
				Content:   content,
				Scope:     scope,
				TopicKey:  topicKey,
			})
			if err != nil {
				return err
			}
			return emit(cmd, res, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "Saved #%d (%s)\n", res.ID, res.Action)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&title, "title", "", "memory title")
	cmd.Flags().StringVar(&typ, "type", "", "memory type (bugfix, decision, architecture, discovery, pattern, config, preference, policy)")
	cmd.Flags().StringVar(&content, "content", "", "memory content")
	cmd.Flags().StringVar(&projectFlag, "project", "", "project name (default: resolved from the working directory)")
	cmd.Flags().StringVar(&scope, "scope", "project", "visibility scope (project, personal, global)")
	cmd.Flags().StringVar(&topicKey, "topic-key", "", "stable topic key; a matching live memory is updated in place")
	cmd.Flags().StringVar(&session, "session", "", "session id (default: OPENCODE_MEM_SESSION_ID or manual-save-<project>)")
	return cmd
}
