package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// cliResult is one invocation of the command tree.
type cliResult struct {
	out string
	err error
}

// runCLI executes opencode-mem with --data-dir dir and the given arguments.
func runCLI(t *testing.T, dir string, args ...string) cliResult {
	t.Helper()
	out := &bytes.Buffer{}
	c := newRootCmd()
	c.SetArgs(append([]string{"--data-dir", dir}, args...))
	c.SetOut(out)
	c.SetErr(io.Discard)
	err := c.Execute()
	return cliResult{out: out.String(), err: err}
}

// runOK executes a command that must succeed and returns its stdout.
func runOK(t *testing.T, dir string, args ...string) string {
	t.Helper()
	r := runCLI(t, dir, args...)
	if r.err != nil {
		t.Fatalf("opencode-mem %s: %v\n%s", strings.Join(args, " "), r.err, r.out)
	}
	return r.out
}

// envelope mirrors the JSON contract for decoding in tests.
type envelope[T any] struct {
	OK    bool `json:"ok"`
	Data  T    `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decode[T any](t *testing.T, out string) envelope[T] {
	t.Helper()
	var env envelope[T]
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	return env
}

// save is a shorthand for a minimal successful save.
func save(t *testing.T, dir, title string, extra ...string) {
	t.Helper()
	args := append([]string{"save", "--title", title, "--type", "bugfix", "--content", "content of " + title, "--project", "x"}, extra...)
	runOK(t, dir, args...)
}

func TestSaveSearchJSONRoundTrip(t *testing.T) {
	dir := t.TempDir()
	runOK(t, dir, "save", "--title", "T", "--type", "bugfix", "--content", "C", "--project", "x", "--json")
	out := runOK(t, dir, "search", "T", "--project", "x", "--json")

	env := decode[struct {
		Items []struct{ Title string }
		Total int
	}](t, out)
	if !env.OK || len(env.Data.Items) != 1 || env.Data.Items[0].Title != "T" || env.Data.Total != 1 {
		t.Fatalf("unexpected search envelope: %s", out)
	}
}

func TestSearchHumanOutput(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "Hook bug")
	out := runOK(t, dir, "search", "Hook", "--project", "x")
	if want := "#1  bugfix  Hook bug  (x)\n"; out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

func TestGetShowsContentVersionsAndRelations(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "T")
	runOK(t, dir, "update", "1", "--title", "T2", "--content", "C2", "--json")
	runOK(t, dir, "judge", "--source-id", "1", "--target-id", "1", "--relation", "supersedes", "--confidence", "0.9", "--json")

	out := runOK(t, dir, "get", "1", "--json")
	env := decode[struct {
		Title     string
		Content   string
		Versions  []struct{ Title string }
		Relations []struct{ Relation string }
	}](t, out)
	if env.Data.Title != "T2" || env.Data.Content != "C2" {
		t.Fatalf("detail = %+v", env.Data)
	}
	if len(env.Data.Versions) != 1 || env.Data.Versions[0].Title != "T" {
		t.Fatalf("versions = %+v", env.Data.Versions)
	}
	if len(env.Data.Relations) != 1 || env.Data.Relations[0].Relation != "supersedes" {
		t.Fatalf("relations = %+v", env.Data.Relations)
	}
}

func TestUpdateCanChangeOnlyContent(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "Keep title")
	runOK(t, dir, "update", "1", "--content", "new body", "--json")

	env := decode[struct {
		Title   string
		Content string
	}](t, runOK(t, dir, "get", "1", "--json"))
	if env.Data.Title != "Keep title" || env.Data.Content != "new body" {
		t.Fatalf("detail = %+v", env.Data)
	}
}

func TestContextReturnsVisibleMemories(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "One")
	save(t, dir, "Two")

	env := decode[struct{ Items []struct{ Title string } }](t, runOK(t, dir, "context", "--project", "x", "--json"))
	if len(env.Data.Items) != 2 {
		t.Fatalf("context items = %+v", env.Data.Items)
	}
}

func TestTimelineListsSessionNeighbours(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "First")
	save(t, dir, "Second")

	env := decode[struct{ Items []struct{ Title string } }](t, runOK(t, dir, "timeline", "1", "--json"))
	if len(env.Data.Items) != 2 || env.Data.Items[0].Title != "First" || env.Data.Items[1].Title != "Second" {
		t.Fatalf("timeline = %+v", env.Data.Items)
	}
}

func TestDeleteSoftThenHard(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "Gone")

	runOK(t, dir, "delete", "1")
	env := decode[struct{ Total int }](t, runOK(t, dir, "search", "Gone", "--project", "x", "--json"))
	if env.Data.Total != 0 {
		t.Fatalf("soft-deleted observation still searchable: %+v", env)
	}
	if r := runCLI(t, dir, "get", "1", "--json"); r.err == nil {
		t.Fatal("get of a soft-deleted observation succeeded")
	} else if env := decode[struct{}](t, r.out); env.OK || env.Error == nil || env.Error.Code != "not_found" {
		t.Fatalf("error envelope = %s", r.out)
	}
	stats := decode[struct {
		Total   int
		Deleted int
	}](t, runOK(t, dir, "stats", "--project", "x", "--json"))
	if stats.Data.Deleted != 1 {
		t.Fatalf("deleted count = %d", stats.Data.Deleted)
	}

	runOK(t, dir, "delete", "1", "--hard")
	stats = decode[struct {
		Total   int
		Deleted int
	}](t, runOK(t, dir, "stats", "--project", "x", "--json"))
	if stats.Data.Total != 0 {
		t.Fatalf("hard delete left %d rows", stats.Data.Total)
	}
	if r := runCLI(t, dir, "delete", "999"); r.err == nil {
		t.Fatal("deleting a missing observation succeeded")
	}
}

func TestPinMovesMemoryToTopOfContext(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "Old")
	save(t, dir, "New")
	runOK(t, dir, "pin", "1")

	env := decode[struct{ Items []struct{ Title string } }](t, runOK(t, dir, "context", "--project", "x", "--json"))
	if env.Data.Items[0].Title != "Old" {
		t.Fatalf("pinned memory not first: %+v", env.Data.Items)
	}
	runOK(t, dir, "unpin", "1")
	env = decode[struct{ Items []struct{ Title string } }](t, runOK(t, dir, "context", "--project", "x", "--json"))
	if env.Data.Items[0].Title != "New" {
		t.Fatalf("unpinned order = %+v", env.Data.Items)
	}
}

func TestSessionLifecycle(t *testing.T) {
	dir := t.TempDir()
	env := decode[struct {
		SessionID string `json:"session_id"`
	}](t, runOK(t, dir, "session", "start", "--project", "x", "--json"))
	if env.Data.SessionID == "" {
		t.Fatal("session start returned no id")
	}
	runOK(t, dir, "session", "end", "--session", env.Data.SessionID, "--json")
	runOK(t, dir, "session", "summary", "--session", env.Data.SessionID, "--summary", "wrapped up", "--json")
}

func TestPromptSaveAndSearch(t *testing.T) {
	dir := t.TempDir()
	env := decode[struct{ ID int64 }](t, runOK(t, dir, "prompt", "save", "--content", "hello prompts", "--project", "x", "--json"))
	if env.Data.ID == 0 {
		t.Fatal("prompt save returned no id")
	}
	search := decode[struct{ Items []struct{ Content string } }](
		t, runOK(t, dir, "prompt", "search", "hello", "--project", "x", "--limit", "5", "--json"))
	if len(search.Data.Items) != 1 || search.Data.Items[0].Content != "hello prompts" {
		t.Fatalf("prompt search = %+v", search.Data.Items)
	}
}

func TestProjectsAndStats(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "X memory", "--project", "x")
	save(t, dir, "Y memory", "--project", "y")

	projects := decode[struct{ Items []struct{ Project string } }](t, runOK(t, dir, "projects", "--json"))
	seen := map[string]bool{}
	for _, p := range projects.Data.Items {
		seen[p.Project] = true
	}
	if !seen["x"] || !seen["y"] {
		t.Fatalf("projects = %+v", projects.Data.Items)
	}

	stats := decode[struct {
		Live   int
		ByType map[string]int
	}](t, runOK(t, dir, "stats", "--project", "x", "--json"))
	if stats.Data.Live != 1 || stats.Data.ByType["bugfix"] != 1 {
		t.Fatalf("stats = %+v", stats.Data)
	}
}

func TestDoctorHealthy(t *testing.T) {
	dir := t.TempDir()
	env := decode[struct {
		OK       bool
		Problems []string
	}](t, runOK(t, dir, "doctor", "--json"))
	if !env.Data.OK || len(env.Data.Problems) != 0 {
		t.Fatalf("doctor report = %+v", env.Data)
	}
}

func TestDoctorProblemsExitNonZero(t *testing.T) {
	dir := t.TempDir()
	runOK(t, dir, "init")

	db, err := sql.Open("sqlite", filepath.Join(dir, "opencode-mem.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO observation_versions(observation_id, title, content, version, created_at)
		VALUES(999, 'orphan', 'x', 1, datetime('now'))`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	r := runCLI(t, dir, "doctor", "--json")
	if r.err == nil {
		t.Fatal("doctor with problems returned no error")
	}
	env := decode[struct{ OK bool }](t, r.out)
	if env.Data.OK {
		t.Fatalf("doctor report should not be OK: %s", r.out)
	}
}

func TestSuggestTopicKey(t *testing.T) {
	dir := t.TempDir()
	env := decode[struct {
		TopicKey string `json:"topic_key"`
	}](t, runOK(t, dir, "suggest-topic-key", "--type", "architecture", "--title", "Auth Model", "--json"))
	if env.Data.TopicKey != "architecture/auth-model" {
		t.Fatalf("topic key = %q", env.Data.TopicKey)
	}
}

func TestJSONErrorEnvelope(t *testing.T) {
	dir := t.TempDir()
	r := runCLI(t, dir, "get", "42", "--json")
	if r.err == nil {
		t.Fatal("get of a missing observation succeeded")
	}
	env := decode[struct{}](t, r.out)
	if env.OK || env.Error == nil || env.Error.Code != "not_found" || env.Error.Message == "" {
		t.Fatalf("error envelope = %s", r.out)
	}
	dec := json.NewDecoder(strings.NewReader(r.out))
	var doc any
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("stdout is not JSON: %v", err)
	}
	if err := dec.Decode(&doc); err != io.EOF {
		t.Fatalf("more than one JSON document on stdout: %s", r.out)
	}
}

func TestInvalidIDIsUsageError(t *testing.T) {
	dir := t.TempDir()
	r := runCLI(t, dir, "get", "abc")
	var ue usageError
	if !errors.As(r.err, &ue) {
		t.Fatalf("want usage error, got %v", r.err)
	}
}

func TestJSONEnvelopeForPreRunErrors(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		args []string
	}{
		{"args validator", []string{"save", "--json", "extra", "--title", "t", "--type", "bugfix", "--content", "c"}},
		{"unknown flag", []string{"search", "--json", "--bogus"}},
		{"unknown command", []string{"nope", "--json"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runCLI(t, dir, tc.args...)
			if r.err == nil {
				t.Fatal("expected an error")
			}
			var ue usageError
			if !errors.As(r.err, &ue) {
				t.Fatalf("want usage error, got %v", r.err)
			}
			env := decode[struct{}](t, r.out)
			if env.OK || env.Error == nil || env.Error.Code != "usage" {
				t.Fatalf("envelope = %s", r.out)
			}
			dec := json.NewDecoder(strings.NewReader(r.out))
			var doc any
			if err := dec.Decode(&doc); err != nil {
				t.Fatalf("stdout is not JSON: %v (%s)", err, r.out)
			}
			if err := dec.Decode(&doc); err != io.EOF {
				t.Fatalf("more than one JSON document on stdout: %s", r.out)
			}
		})
	}
}

func TestScopeVisibility(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "personal secret", "--scope", "personal")
	save(t, dir, "global note", "--scope", "global")

	defaultSearch := decode[struct{ Total int }](t, runOK(t, dir, "search", "personal", "--project", "x", "--json"))
	if defaultSearch.Data.Total != 0 {
		t.Fatal("personal memory leaked into the default search")
	}
	allSearch := decode[struct{ Total int }](t, runOK(t, dir, "search", "personal", "--project", "x", "--all-scopes", "--json"))
	if allSearch.Data.Total != 1 {
		t.Fatal("--all-scopes did not include the personal memory")
	}
	scoped := decode[struct{ Total int }](t, runOK(t, dir, "search", "personal", "--project", "x", "--scope", "personal", "--json"))
	if scoped.Data.Total != 1 {
		t.Fatal("--scope personal did not widen visibility")
	}
	otherProject := decode[struct{ Total int }](t, runOK(t, dir, "search", "global", "--project", "y", "--json"))
	if otherProject.Data.Total != 1 {
		t.Fatal("global memory not visible from another project")
	}
}

func TestInitCreatesDatabase(t *testing.T) {
	dir := t.TempDir()
	env := decode[struct {
		DataDir  string `json:"data_dir"`
		Database string `json:"database"`
	}](t, runOK(t, dir, "init", "--json"))
	if env.Data.DataDir != dir {
		t.Fatalf("data dir = %q, want %q", env.Data.DataDir, dir)
	}
	if _, err := os.Stat(env.Data.Database); err != nil {
		t.Fatalf("database not created: %v", err)
	}
}

// TestBackupRestoreJSONEnvelope pins that both commands emit the JSON envelope
// and accept their path either positionally or by flag.
func TestBackupRestoreJSONEnvelope(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "kept")

	backupPath := filepath.Join(t.TempDir(), "snapshot.db")
	env := decode[struct {
		Database string `json:"database"`
		Path     string `json:"path"`
	}](t, runOK(t, dir, "backup", backupPath, "--json"))
	if env.Data.Path != backupPath || env.Data.Database == "" {
		t.Fatalf("backup data = %+v", env.Data)
	}

	flagPath := filepath.Join(t.TempDir(), "snapshot-flag.db")
	env = decode[struct {
		Database string `json:"database"`
		Path     string `json:"path"`
	}](t, runOK(t, dir, "backup", "--out", flagPath, "--json"))
	if env.Data.Path != flagPath {
		t.Fatalf("backup --out data = %+v", env.Data)
	}

	renv := decode[struct {
		Database string `json:"database"`
		From     string `json:"from"`
		Snapshot string `json:"snapshot"`
	}](t, runOK(t, dir, "restore", "--from", flagPath, "--json"))
	if renv.Data.From != flagPath || renv.Data.Snapshot == "" || renv.Data.Database == "" {
		t.Fatalf("restore data = %+v", renv.Data)
	}

	// The positional form still restores.
	runOK(t, dir, "restore", backupPath)
}
