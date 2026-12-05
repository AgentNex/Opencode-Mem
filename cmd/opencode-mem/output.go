package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/jsonio"
	"github.com/gentleman-programming/opencode-mem/internal/project"
	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// openStore resolves the data directory from the environment and opens the
// memory database. The caller owns the returned store and must close it.
func openStore(cmd *cobra.Command) (*store.Store, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	return store.Open(cfg)
}

// jsonOutput reports whether --json was passed. --json is a persistent flag of
// the root command, so it is looked up on the command and on its inherited set.
func jsonOutput(cmd *cobra.Command) bool {
	if f := cmd.Flags().Lookup("json"); f != nil {
		return f.Value.String() == "true"
	}
	if f := cmd.InheritedFlags().Lookup("json"); f != nil {
		return f.Value.String() == "true"
	}
	return false
}

// emit renders data as the JSON envelope when --json is set, and otherwise
// calls the human renderer.
func emit(cmd *cobra.Command, data any, human func() error) error {
	if jsonOutput(cmd) {
		return jsonio.Write(cmd.OutOrStdout(), data)
	}
	return human()
}

// jsonRequested reports whether the invocation asked for JSON output. Unlike
// jsonOutput it also looks at the unparsed arguments, so it still answers after
// a flag-parse error that stopped before --json was consumed.
func jsonRequested(cmd *cobra.Command) bool {
	if jsonOutput(cmd) {
		return true
	}
	for _, arg := range cmd.Flags().Args() {
		if arg == "--json" || arg == "--json=true" {
			return true
		}
	}
	return false
}

// writePreRunError emits the JSON error envelope for a failure that happened
// before RunE (flag parsing, argument validation, pre-run hooks). Those paths
// have not written anything yet, so this is the only document.
func writePreRunError(cmd *cobra.Command, err error) {
	if !jsonRequested(cmd) {
		return
	}
	_ = jsonio.WriteError(cmd.OutOrStdout(), errorCode(err), err.Error())
}

// wrapArgs decorates every command's argument validator so a validation
// failure still produces the JSON envelope when --json was requested.
func wrapArgs(root *cobra.Command) {
	for _, child := range root.Commands() {
		wrapArgs(child)
	}
	original := root.Args
	root.Args = func(cmd *cobra.Command, args []string) error {
		if original == nil {
			return nil
		}
		err := original(cmd, args)
		if err != nil {
			writePreRunError(cmd, err)
		}
		return err
	}
}

// listData builds the page envelope used by every list command.
func listData(items any, total, limit, offset int) jsonio.List {
	return jsonio.List{Items: items, Total: total, Limit: limit, Offset: offset}
}

// resolveProject returns the project a command operates on: the --project
// override when given, else the project resolved from the working directory.
func resolveProject(cmd *cobra.Command, override string) (string, error) {
	if override != "" {
		return project.Normalize(override), nil
	}
	cwd, err := workingDir()
	if err != nil {
		return "", err
	}
	return project.Resolve(cwd)
}

// workingDir returns the current directory.
func workingDir() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("resolve working directory: %w", err)
	}
	return cwd, nil
}

// sessionID returns the explicit session flag, the OPENCODE_MEM_SESSION_ID override,
// or the default manual-save session for the project.
func sessionID(flagValue, projectName string) string {
	if flagValue != "" {
		return flagValue
	}
	if env := os.Getenv("OPENCODE_MEM_SESSION_ID"); env != "" {
		return env
	}
	return store.DefaultSessionID(projectName)
}

// ensureSession records the working directory on the session before a save so
// an auto-created session keeps the directory it was first used from.
func ensureSession(st *store.Store, cmd *cobra.Command, id, projectName string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}
	_, err = st.EnsureSession(cmd.Context(), id, projectName, cwd)
	return err
}

// idArg parses the single observation id every id-scoped command takes.
func idArg(args []string) (int64, error) {
	if len(args) != 1 {
		return 0, usagef("expected exactly one observation id")
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id <= 0 {
		return 0, usagef("invalid observation id %q", args[0])
	}
	return id, nil
}

// noArgs rejects positional arguments with a usage error.
func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return usagef("unexpected argument %q", args[0])
	}
	return nil
}

// reportedError marks a failure whose JSON document was already written by the
// command itself (doctor prints its report before exiting non-zero).
type reportedError struct{ err error }

func (e reportedError) Error() string { return e.err.Error() }
func (e reportedError) Unwrap() error { return e.err }

// command wraps a RunE so a failure still emits the JSON error envelope on
// stdout when --json is set.
func command(run func(cmd *cobra.Command, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		err := run(cmd, args)
		if err == nil || !jsonOutput(cmd) {
			return err
		}
		var reported reportedError
		if errors.As(err, &reported) {
			return err
		}
		_ = jsonio.WriteError(cmd.OutOrStdout(), errorCode(err), err.Error())
		return err
	}
}

// errorCode maps an error to the machine-readable code in the JSON envelope.
func errorCode(err error) string {
	var ue usageError
	switch {
	case errors.As(err, &ue):
		return "usage"
	case errors.Is(err, sql.ErrNoRows):
		return "not_found"
	default:
		return "error"
	}
}

// writeHits renders search-style results, one line per hit.
func writeHits(w io.Writer, hits []store.SearchHit) error {
	for _, h := range hits {
		name := h.Project
		if name == "" {
			name = "global"
		}
		if _, err := fmt.Fprintf(w, "#%d  %s  %s  (%s)\n", h.ID, h.Type, h.Title, name); err != nil {
			return err
		}
	}
	return nil
}

// writeDetail renders a full observation: header, metadata, content, versions
// and relations.
func writeDetail(w io.Writer, d store.ObservationDetail) error {
	var b strings.Builder
	fmt.Fprintf(&b, "#%d  %s  %s\n", d.ID, d.Type, d.Title)
	name := d.Project
	if name == "" {
		name = "global"
	}
	fmt.Fprintf(&b, "project: %s  scope: %s  state: %s\n", name, d.Scope, d.State)
	if d.TopicKey != "" {
		fmt.Fprintf(&b, "topic: %s\n", d.TopicKey)
	}
	fmt.Fprintf(&b, "created: %s  updated: %s\n", d.CreatedAt, d.UpdatedAt)
	fmt.Fprintf(&b, "\n%s\n", d.Content)
	if len(d.Versions) > 0 {
		fmt.Fprintf(&b, "\nversions: %d\n", len(d.Versions))
		for _, v := range d.Versions {
			fmt.Fprintf(&b, "  v%d  %s  %s\n", v.Version, v.CreatedAt, v.Title)
		}
	}
	if len(d.Relations) > 0 {
		fmt.Fprintf(&b, "\nrelations: %d\n", len(d.Relations))
		for _, r := range d.Relations {
			fmt.Fprintf(&b, "  #%d %s #%d  (%s, confidence %.2f)\n", r.SourceID, r.Relation, r.TargetID, r.JudgmentStatus, r.Confidence)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
