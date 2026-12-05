package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

// sessionData is the JSON result of the session subcommands.
type sessionData struct {
	SessionID string `json:"session_id"`
}

func newSessionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "session",
		Short: "Manage agent sessions",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newSessionStartCmd(), newSessionEndCmd(), newSessionSummaryCmd())
	return cmd
}

func newSessionStartCmd() *cobra.Command {
	var projectFlag string
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start a new session and print its id",
		Args:  noArgs,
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

			cwd, err := workingDir()
			if err != nil {
				return err
			}
			id, err := st.StartSession(cmd.Context(), proj, cwd)
			if err != nil {
				return err
			}
			data := sessionData{SessionID: id}
			return emit(cmd, data, func() error {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), id)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&projectFlag, "project", "", "project name (default: resolved from the working directory)")
	return cmd
}

func newSessionEndCmd() *cobra.Command {
	var session string
	cmd := &cobra.Command{
		Use:   "end",
		Short: "Mark a session as finished",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			sid := session
			if sid == "" {
				sid = os.Getenv("OPENCODE_MEM_SESSION_ID")
			}
			if sid == "" {
				return usagef("--session is required")
			}
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			if err := st.EndSession(cmd.Context(), sid); err != nil {
				return err
			}
			data := sessionData{SessionID: sid}
			return emit(cmd, data, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "Ended session %s\n", sid)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&session, "session", "", "session id (default: OPENCODE_MEM_SESSION_ID)")
	return cmd
}

func newSessionSummaryCmd() *cobra.Command {
	var session, summary string
	cmd := &cobra.Command{
		Use:   "summary [text]",
		Short: "Store a summary for a session",
		RunE: command(func(cmd *cobra.Command, args []string) error {
			if session == "" {
				session = os.Getenv("OPENCODE_MEM_SESSION_ID")
			}
			if session == "" {
				return usagef("--session is required")
			}
			text := summary
			if text == "" {
				text = strings.Join(args, " ")
			}
			if strings.TrimSpace(text) == "" {
				return usagef("a summary is required (--summary or positional text)")
			}
			st, err := openStore(cmd)
			if err != nil {
				return err
			}
			defer st.Close()

			if err := st.SummarizeSession(cmd.Context(), session, text); err != nil {
				return err
			}
			data := sessionData{SessionID: session}
			return emit(cmd, data, func() error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "Summarized session %s\n", session)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&session, "session", "", "session id")
	cmd.Flags().StringVar(&summary, "summary", "", "summary text")
	return cmd
}
