# Opencode-Mem for Termux Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a local-first persistent memory tool for AI coding agents in Go + SQLite with a TypeScript MCP server, HTTP API, daemon, sync/cloud replication and a TUI, running natively on Termux ARM64 with no cgo.

**Architecture:** A single Go binary owns SQLite+FTS5 (`modernc.org/sqlite`, pure Go). CLI, HTTP server, daemon, TUI, sync and cloud are all thin interfaces over `internal/store`. The TypeScript MCP server is stateless: it spawns the CLI with `--json` (or calls the HTTP API when `OPENCODE_MEM_URL` is set).

**Tech Stack:** Go 1.27 (Termux), `modernc.org/sqlite`, `spf13/cobra`, `charmbracelet/bubbletea`+`lipgloss`, `gopkg.in/yaml.v3`; Node 24, `@modelcontextprotocol/server`, `zod/v4`, TypeScript, `node:test`.

**Spec:** `docs/superpowers/specs/2026-12-05-opencode-mem-design.md`

## Global Constraints

- Module `github.com/gentleman-programming/opencode-mem`; binary name `opencode-mem`.
- `CGO_ENABLED=0` on every Go build and test; only `modernc.org/sqlite` (driver name `"sqlite"`).
- FTS5 tokenizer exactly `trigram remove_diacritics 1`.
- Data dir `$OPENCODE_MEM_DATA_DIR`, else `$XDG_DATA_HOME/opencode-mem`, else `~/.local/share/opencode-mem`.
- JSON envelope exactly `{"ok":true,"data":...}` / `{"ok":false,"error":{"code":"...","message":"..."}}` on every command and endpoint.
- Exit codes: `0` ok, `1` runtime error, `2` usage error. Human output on stdout, diagnostics on stderr.
- HTTP binds loopback only; bearer token file mode `0600`; `/health` is the only unauthenticated route.
- Default visibility: `project` + `global`; `personal` only on request; pinned always in context.
- Project name: git origin repo name, else toplevel dir basename, lowercased and trimmed.
- No native npm modules; no bundler.
- The project root starts empty (no git repo yet): run `git init -b main` there before Task 1.
- Every task ends with `go test ./...` (and `npm test` once the MCP package exists) passing and a commit.

## Review Focus

- A 2-character search query (trigram FTS returns nothing) must still find matches via the LIKE fallback.
- Two processes writing at once (CLI + daemon) must not fail with `SQLITE_BUSY`; they wait on the busy timeout.
- Opening a database whose `PRAGMA user_version` is newer than this binary must refuse to write, not destroy it.
- Importing the same sync chunk twice must change nothing (idempotent).
- Non-ASCII text (diacritics, CJK) must round-trip through save, search and export/import.
- The build with `CGO_ENABLED=0` must succeed on android/arm64 with no native toolchain.

## File Structure

```
opencode-mem/
  go.mod
  cmd/opencode-mem/            main.go, root.go, and one file per command group
  internal/config/       data dir, paths, remotes
  internal/project/      project identity from cwd/git
  internal/store/        schema.go, store.go, sessions.go, observations.go, search.go,
                         context.go, prompts.go, relations.go, stats.go, doctor.go,
                         syncjournal.go, export.go, import.go, backup.go
  internal/jsonio/       envelope types and writers
  internal/server/       server.go, auth.go, handlers.go
  internal/daemon/       daemon.go (pidfile, start/stop/status)
  internal/sync/         sync.go (push/pull)
  internal/cloud/        cloud.go (remote server handler, remotes)
  internal/tui/          app.go, views.go
  mcp/                   package.json, tsconfig.json, src/index.ts, src/opencode-mem.ts, src/tools.ts, test/
  scripts/build-termux.sh
```

---

## Phase 0 — Foundation

### Task 1: Go module, CLI skeleton and config paths

**Files:**
- Create: `go.mod`, `cmd/opencode-mem/main.go`, `cmd/opencode-mem/root.go`, `internal/config/config.go`, `internal/config/config_test.go`

**Interfaces:**
- Produces: `config.Load() (Config, error)`; `type Config struct { DataDir, DBPath, TokenPath, ServerInfoPath, PIDPath, LogPath, RemotesPath string }`; `func (c Config) EnsureDir() error`.

- [ ] **Step 1: Write the failing test**

```go
func TestLoadUsesEnvDataDir(t *testing.T) {
    t.Setenv("OPENCODE_MEM_DATA_DIR", "/tmp/opencode-mem-test")
    c, err := Load()
    if err != nil { t.Fatal(err) }
    if c.DataDir != "/tmp/opencode-mem-test" { t.Fatalf("got %q", c.DataDir) }
    if c.DBPath != "/tmp/opencode-mem-test/opencode-mem.db" { t.Fatalf("got %q", c.DBPath) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/config -run TestLoadUsesEnvDataDir -v`
Expected: FAIL (package has no `Load`).

- [ ] **Step 3: Implement `Load` and the root command**

`Load` resolves `OPENCODE_MEM_DATA_DIR` → `XDG_DATA_HOME/opencode-mem` → `~/.local/share/opencode-mem` and fills every path field (`opencode-mem.db`, `token`, `server.json`, `daemon.pid`, `daemon.log`, `remotes.json`). `root.go` defines the cobra root with `SilenceUsage`/`SilenceErrors`, a `--data-dir` persistent flag overriding the env, and `--version`. `main.go` only calls `Execute()` and maps errors to exit codes 1/2.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/config -v && CGO_ENABLED=0 go build ./cmd/opencode-mem`
Expected: PASS and a built binary.

- [ ] **Step 5: Commit**

```bash
git add go.mod cmd/opencode-mem internal/config
git commit -m "feat: CLI skeleton and config paths"
```

### Task 2: Store open, schema migration and doctor integrity

**Files:**
- Create: `internal/store/schema.go`, `internal/store/store.go`, `internal/store/store_test.go`

**Interfaces:**
- Consumes: `config.Config`.
- Produces: `func Open(cfg config.Config) (*Store, error)`; `func (s *Store) Close() error`; `type Store struct { DB *sql.DB; Cfg config.Config }`; `const SchemaVersion = 1`.

- [ ] **Step 1: Write the failing tests**

```go
func TestOpenCreatesSchemaAndFTSTables(t *testing.T) {
    s := openTestStore(t)
    var n int
    s.DB.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name IN ('observations','observations_fts','prompts_fts')`).Scan(&n)
    if n != 3 { t.Fatalf("expected 3 tables, got %d", n) }
}
func TestOpenRefusesFutureSchema(t *testing.T) {
    cfg := testConfig(t)
    s, _ := Open(cfg); s.DB.Exec(`PRAGMA user_version = 99`); s.Close()
    _, err := Open(cfg)
    if err == nil { t.Fatal("expected refusal for future schema") }
}
func TestConcurrentWritersWaitInsteadOfFailing(t *testing.T) {
    cfg := testConfig(t)
    a, _ := Open(cfg); b, _ := Open(cfg)
    defer a.Close(); defer b.Close()
    var wg sync.WaitGroup
    errs := make(chan error, 20)
    for i := 0; i < 10; i++ {
        wg.Add(2)
        go func(i int) { defer wg.Done(); _, err := a.SaveObservation(context.Background(), SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: fmt.Sprint(i), Content: "c", Scope: "project"}); errs <- err }(i)
        go func(i int) { defer wg.Done(); _, err := b.SaveObservation(context.Background(), SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: fmt.Sprint(100 + i), Content: "c", Scope: "project"}); errs <- err }(i)
    }
    wg.Wait(); close(errs)
    for err := range errs { if err != nil { t.Fatalf("writer failed: %v", err) } }
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `CGO_ENABLED=0 go test ./internal/store -run 'TestOpen' -v`
Expected: FAIL (no `Open`).

- [ ] **Step 3: Implement `Open`, migrations and pragmas**

DSN: `file:<DBPath>?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)`. Set `db.SetMaxOpenConns(1)` for deterministic writes. `schema.go` holds the full DDL from the spec (tables, indexes, FTS virtual tables with triggers `observations_ai/ad/au` and `prompts_ai/ad/au`). Migration reads `PRAGMA user_version`; if greater than `SchemaVersion` return an error "database schema is newer than this binary"; otherwise run the DDL in one transaction and stamp `SchemaVersion`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=0 go test ./internal/store -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store
git commit -m "feat: store open, schema and migrations"
```

### Task 3: Project identity resolution

**Files:**
- Create: `internal/project/project.go`, `internal/project/project_test.go`

**Interfaces:**
- Produces: `func Resolve(dir string) (string, error)` and `func Normalize(name string) string`.

- [ ] **Step 1: Write the failing tests**

```go
func TestResolveFallsBackToBasename(t *testing.T) {
    got, err := Resolve(t.TempDir()+"/MyRepo")
    if err != nil { t.Fatal(err) }
    if got != "myrepo" { t.Fatalf("got %q", got) }
}
func TestNormalize(t *testing.T) {
    if Normalize("  Gentleman-Programming/Opencode-Mem ") != "opencode-mem" { t.Fatal(Normalize("  Gentleman-Programming/Opencode-Mem ")) }
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `CGO_ENABLED=0 go test ./internal/project -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

`Resolve` runs `git -C dir remote get-url origin` (timeout 1s); on success takes the last path segment without `.git`; otherwise `filepath.Base(dir)`. Both paths go through `Normalize` (lowercase, trim, strip `.git`, replace spaces with `-`). Tests create the directory first and tolerate a non-repo temp dir.

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=0 go test ./internal/project -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/project
git commit -m "feat: project identity resolution"
```

---

## Phase 1 — Memory core

### Task 4: Sessions

**Files:**
- Create: `internal/store/sessions.go`, `internal/store/sessions_test.go`

**Interfaces:**
- Consumes: `Store`.
- Produces: `func (s *Store) EnsureSession(ctx context.Context, id, project, dir string) (string, error)`; `func (s *Store) StartSession(ctx, project, dir string) (string, error)`; `func (s *Store) EndSession(ctx, id string) error`; `func (s *Store) SummarizeSession(ctx, id, summary string) error`; `func DefaultSessionID(project string) string`.

- [ ] **Step 1: Write the failing tests**

```go
func TestEnsureSessionIsIdempotent(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    a, _ := s.EnsureSession(ctx, "manual-save-x", "x", "/tmp/x")
    b, _ := s.EnsureSession(ctx, "manual-save-x", "x", "/tmp/x")
    if a != b { t.Fatal("session id changed") }
    var n int; s.DB.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n)
    if n != 1 { t.Fatalf("got %d sessions", n) }
}
func TestStartSessionReturnsUniqueID(t *testing.T) {
    s := openTestStore(t)
    a, _ := s.StartSession(context.Background(), "x", "/tmp/x")
    b, _ := s.StartSession(context.Background(), "x", "/tmp/x")
    if a == b { t.Fatal("ids must differ") }
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `CGO_ENABLED=0 go test ./internal/store -run 'TestEnsureSession|TestStartSession' -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

`DefaultSessionID` returns `manual-save-<project>`. `EnsureSession` is `INSERT INTO sessions(id,project,directory) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET project=excluded.project`. `StartSession` generates `sess-<unixnano>-<4 random hex>` and inserts. `EndSession` sets `ended_at=datetime('now')`; `SummarizeSession` sets `summary`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=0 go test ./internal/store -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/sessions.go internal/store/sessions_test.go
git commit -m "feat: session lifecycle"
```

### Task 5: Save observation with exact dedupe

**Files:**
- Create: `internal/store/observations.go`, `internal/store/observations_test.go`

**Interfaces:**
- Produces: `type SaveInput struct { SessionID, Project, Type, Title, Content, Scope, TopicKey string }`; `type SaveResult struct { ID int64; Action string; RevisionCount, DuplicateCount int }`; `func (s *Store) SaveObservation(ctx context.Context, in SaveInput) (SaveResult, error)`; `func NormalizedHash(typ, title, content string) string`.

- [ ] **Step 1: Write the failing tests**

```go
func TestSaveThenDedupe(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    in := SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "N+1", Content: "fixed", Scope: "project"}
    a, _ := s.SaveObservation(ctx, in)
    b, _ := s.SaveObservation(ctx, in)
    if a.Action != "created" || b.Action != "deduped" { t.Fatalf("%s %s", a.Action, b.Action) }
    if a.ID != b.ID { t.Fatal("dedupe must reuse the row") }
    var dc int; s.DB.QueryRow(`SELECT duplicate_count FROM observations WHERE id=?`, a.ID).Scan(&dc)
    if dc != 2 { t.Fatalf("duplicate_count=%d", dc) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestSaveThenDedupe -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

Inside one transaction: `EnsureSession`; compute `NormalizedHash` (sha256 of lowercased, whitespace-collapsed type+title+content); look for a live row with the same hash+project+scope+type+title; if found bump `duplicate_count`, `last_seen_at`, `updated_at` and return `deduped`; else insert and return `created`. When `TopicKey != ""` delegate to the topic upsert path (Task 6) and return `updated`.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestSaveThenDedupe -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/observations.go internal/store/observations_test.go
git commit -m "feat: save observation with dedupe"
```

### Task 6: Topic upsert, versions and supersedes

**Files:**
- Modify: `internal/store/observations.go`
- Create: `internal/store/topics.go`, `internal/store/topics_test.go`

**Interfaces:**
- Produces: `func (s *Store) upsertTopic(ctx context.Context, tx *sql.Tx, in SaveInput) (SaveResult, error)`.

- [ ] **Step 1: Write the failing test**

```go
func TestTopicUpsertBumpsRevisionAndSupersedes(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    in := SaveInput{SessionID: "manual-save-x", Project: "x", Type: "architecture", Title: "Auth", Content: "v1", Scope: "project", TopicKey: "architecture/auth"}
    a, _ := s.SaveObservation(ctx, in)
    in.Content = "v2"
    b, _ := s.SaveObservation(ctx, in)
    if a.ID != b.ID || b.RevisionCount != 2 { t.Fatalf("%+v %+v", a, b) }
    var n int; s.DB.QueryRow(`SELECT count(*) FROM observation_versions WHERE observation_id=?`, a.ID).Scan(&n)
    if n != 1 { t.Fatalf("versions=%d", n) }
    var rel string; s.DB.QueryRow(`SELECT relation FROM memory_relations WHERE source_id=? AND target_id=?`, a.ID, a.ID).Scan(&rel)
    if rel != "supersedes" { t.Fatalf("relation=%q", rel) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestTopicUpsert -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

Find the live row for `project+scope+topic_key`; if none, insert normally. If found, copy the old title/content into `observation_versions` with `version = revision_count`, update the row (`revision_count+1`, new content, `updated_at`), and insert a `memory_relations(source_id, target_id, relation='supersedes', confidence=1.0, judgment_status='resolved')` from the observation to itself (self-relation records the supersede event) plus set `superseded_by` to the new revision's sync id when one exists.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestTopicUpsert -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/topics.go internal/store/topics_test.go internal/store/observations.go
git commit -m "feat: topic upsert with versions and supersedes"
```

### Task 7: Search with FTS, filters, scopes and short-query fallback

**Files:**
- Create: `internal/store/search.go`, `internal/store/search_test.go`

**Interfaces:**
- Produces: `type SearchQuery struct { Text, Project, Type, Scope string; Limit, Offset int; AllScopes bool }`; `type SearchHit struct { ID int64; Type, Title, Snippet, Project, Scope, TopicKey, State string; Rank float64; CreatedAt, UpdatedAt string }`; `func (s *Store) SearchObservations(ctx context.Context, q SearchQuery) ([]SearchHit, int, error)`.

- [ ] **Step 1: Write the failing tests**

```go
func TestSearchFindsSubstringAndTwoCharQuery(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "Auth nil panic", Content: "token middleware", Scope: "project"})
    for _, q := range []string{"auth", "au"} {
        hits, _, err := s.SearchObservations(ctx, SearchQuery{Text: q, Project: "x", Limit: 10})
        if err != nil { t.Fatal(err) }
        if len(hits) != 1 { t.Fatalf("query %q: %d hits", q, len(hits)) }
    }
}
func TestSearchScopeFiltering(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "config", Title: "global note", Content: "g", Scope: "global"})
    s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "y", Type: "config", Title: "other project", Content: "o", Scope: "project"})
    hits, _, _ := s.SearchObservations(ctx, SearchQuery{Text: "note", Project: "x", Limit: 10})
    if len(hits) != 1 { t.Fatalf("global must be visible in project x: %d", len(hits)) }
}
func TestSearchHandlesNonASCII(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "discovery", Title: "Café résumé", Content: "naïve façade 日本語", Scope: "project"})
    for _, q := range []string{"café", "日本語", "naïve"} {
        hits, _, err := s.SearchObservations(ctx, SearchQuery{Text: q, Project: "x", Limit: 10})
        if err != nil || len(hits) != 1 { t.Fatalf("query %q: %d %v", q, len(hits), err) }
    }
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `CGO_ENABLED=0 go test ./internal/store -run 'TestSearch' -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

If `len([]rune(text)) >= 3`, query `observations_fts MATCH ?` with the text quoted; else `LIKE '%text%'` over title/content. Filters: `deleted_at IS NULL`, project (`project = ? OR scope = 'global'`), type, scope. Ranking: `bm25` ascending, then pinned desc, then `updated_at` desc. Snippet via `snippet(observations_fts, 1, '', '', '…', 12)` when FTS, else first 160 chars. Default limit 20, max 200.

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=0 go test ./internal/store -run 'TestSearch' -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/search.go internal/store/search_test.go
git commit -m "feat: FTS search with filters and short-query fallback"
```

### Task 8: Context (recent + pinned, budget)

**Files:**
- Create: `internal/store/context.go`, `internal/store/context_test.go`

**Interfaces:**
- Produces: `func (s *Store) Context(ctx context.Context, project string, budget int) ([]SearchHit, error)`.

- [ ] **Step 1: Write the failing test**

```go
func TestContextIncludesPinnedFirstAndHonoursBudget(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    a, _ := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "decision", Title: "pinned", Content: "p", Scope: "project"})
    s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "decision", Title: "recent", Content: "r", Scope: "project"})
    s.SetPinned(ctx, a.ID, true)
    hits, _ := s.Context(ctx, "x", 1)
    if len(hits) != 1 || hits[0].Title != "pinned" { t.Fatalf("%+v", hits) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestContext -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

Query live rows visible to the project (project+global, plus personal if asked), order pinned desc, `updated_at` desc, limit by budget (default 20). Each hit includes computed `State` (`active` / `needs_review` from `review_after`).

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestContext -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/context.go internal/store/context_test.go
git commit -m "feat: memory context with pinning and budget"
```

### Task 9: Get, timeline, update, delete and pin

**Files:**
- Modify: `internal/store/observations.go`
- Create: `internal/store/observation_detail.go`, `internal/store/observation_detail_test.go`

**Interfaces:**
- Produces: `type ObservationDetail struct { SearchHit; Content string; Versions []Version; Relations []Relation; DeletedAt *string }`; `func (s *Store) GetObservation(ctx, id int64) (ObservationDetail, error)`; `func (s *Store) Timeline(ctx, id int64) ([]SearchHit, error)`; `func (s *Store) UpdateObservation(ctx, id int64, title, content string) (ObservationDetail, error)`; `func (s *Store) DeleteObservation(ctx, id int64, hard bool) error`; `func (s *Store) SetPinned(ctx, id int64, pinned bool) error`.

- [ ] **Step 1: Write the failing tests**

```go
func TestGetTimelineUpdateDelete(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    a, _ := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t1", Content: "c1", Scope: "project"})
    b, _ := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t2", Content: "c2", Scope: "project"})
    tl, _ := s.Timeline(ctx, a.ID)
    if len(tl) != 2 || tl[0].ID != a.ID && tl[1].ID != b.ID { t.Fatalf("%+v", tl) }
    s.UpdateObservation(ctx, a.ID, "t1b", "c1b")
    d, _ := s.GetObservation(ctx, a.ID)
    if d.Title != "t1b" || len(d.Versions) != 1 { t.Fatalf("%+v", d) }
    s.DeleteObservation(ctx, a.ID, false)
    if _, err := s.GetObservation(ctx, a.ID); err == nil { t.Fatal("soft-deleted must not resolve") }
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestGetTimeline -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

`GetObservation` filters `deleted_at IS NULL` and joins versions and relations. `Timeline` returns the session's live rows ordered by `created_at`. `UpdateObservation` writes a version row, then updates title/content/updated_at. `DeleteObservation` sets `deleted_at` or deletes the row plus versions/relations in a transaction. `SetPinned` updates `pinned`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestGetTimeline -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/observation_detail.go internal/store/observation_detail_test.go internal/store/observations.go
git commit -m "feat: observation detail, timeline, update, delete, pin"
```

### Task 10: Prompts

**Files:**
- Create: `internal/store/prompts.go`, `internal/store/prompts_test.go`

**Interfaces:**
- Produces: `type Prompt struct { ID int64; SessionID, Project, Content, CreatedAt string }`; `func (s *Store) SavePrompt(ctx, sessionID, project, content string) (int64, error)`; `func (s *Store) SearchPrompts(ctx, text, project string, limit int) ([]Prompt, error)`.

- [ ] **Step 1: Write the failing test**

```go
func TestSaveAndSearchPrompts(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    s.SavePrompt(ctx, "manual-save-x", "x", "please fix the auth middleware")
    got, _ := s.SearchPrompts(ctx, "auth", "x", 10)
    if len(got) != 1 { t.Fatalf("%d", len(got)) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestSaveAndSearchPrompts -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

`SavePrompt` ensures the session then inserts. `SearchPrompts` uses `prompts_fts` for ≥3 runes, LIKE otherwise, project filter with global visibility, `deleted_at`-free by nature.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestSaveAndSearchPrompts -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/prompts.go internal/store/prompts_test.go
git commit -m "feat: prompt capture and search"
```

### Task 11: Relations, judgment and topic-key suggestion

**Files:**
- Create: `internal/store/relations.go`, `internal/store/relations_test.go`, `internal/topic/topic.go`, `internal/topic/topic_test.go`

**Interfaces:**
- Produces: `type Relation struct { ID, SourceID, TargetID int64; Relation string; Confidence float64; JudgmentStatus, CreatedAt string }`; `func (s *Store) Judge(ctx, source, target int64, relation string, confidence float64) (int64, error)`; `func (s *Store) Relations(ctx, observationID int64) ([]Relation, error)`; `func SuggestTopicKey(typ, title string) string`.

- [ ] **Step 1: Write the failing tests**

```go
func TestJudgePersistsRelation(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    a, _ := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "decision", Title: "a", Content: "a", Scope: "project"})
    b, _ := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "decision", Title: "b", Content: "b", Scope: "project"})
    s.Judge(ctx, a.ID, b.ID, "supersedes", 0.9)
    rels, _ := s.Relations(ctx, a.ID)
    if len(rels) != 1 || rels[0].JudgmentStatus != "resolved" { t.Fatalf("%+v", rels) }
}
func TestSuggestTopicKey(t *testing.T) {
    if got := SuggestTopicKey("architecture", "Auth Model!"); got != "architecture/auth-model" { t.Fatal(got) }
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `CGO_ENABLED=0 go test ./internal/store ./internal/topic -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

`Judge` inserts a resolved relation (validating the relation enum). `Relations` returns rows where the id is source or target. `SuggestTopicKey` slugifies the title (lowercase, non-alphanumerics → `-`, collapse) and prefixes the type family (`bugfix`→`bug`, `architecture`→`architecture`, `decision`→`decision`, `pattern`→`pattern`, `config`→`config`, `preference`→`preference`, `policy`→`policy`, `discovery`→`discovery`).

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=0 go test ./internal/store ./internal/topic -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/relations.go internal/store/relations_test.go internal/topic
git commit -m "feat: relations, judgment and topic-key suggestion"
```

### Task 12: Projects, stats and doctor checks

**Files:**
- Create: `internal/store/stats.go`, `internal/store/doctor.go`, `internal/store/stats_test.go`

**Interfaces:**
- Produces: `type ProjectCount struct { Project string; Count int }`; `type Stats struct { Total, Live, Deleted, Pinned, NeedsReview int; ByType, ByScope map[string]int; Projects []ProjectCount }`; `type DoctorReport struct { OK bool; SchemaVersion int; Integrity string; FTSOK bool; Problems []string }`; `func (s *Store) Stats(ctx context.Context, project string) (Stats, error)`; `func (s *Store) Doctor(ctx context.Context) (DoctorReport, error)`.

- [ ] **Step 1: Write the failing test**

```go
func TestDoctorReportsHealthyFreshDB(t *testing.T) {
    s := openTestStore(t)
    r, err := s.Doctor(context.Background())
    if err != nil || !r.OK || !r.FTSOK { t.Fatalf("%+v %v", r, err) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestDoctor -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

`Stats` aggregates with SQL (counts, group by type/scope, project list). `Doctor` runs `PRAGMA integrity_check`, compares `user_version` with `SchemaVersion`, verifies `observations_fts` and `prompts_fts` exist and are queryable, and checks for orphaned versions.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestDoctor -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/stats.go internal/store/doctor.go internal/store/stats_test.go
git commit -m "feat: stats and doctor diagnostics"
```

---

## Phase 2 — CLI and the JSON contract

### Task 13: JSON envelope and output helpers

**Files:**
- Create: `internal/jsonio/jsonio.go`, `internal/jsonio/jsonio_test.go`

**Interfaces:**
- Produces: `type Envelope struct { OK bool; Data any; Error *Error }`; `type Error struct { Code, Message string }`; `type List struct { Items any; Total, Limit, Offset int }`; `func Write(w io.Writer, data any) error`; `func WriteError(w io.Writer, code, message string) error`; `func WriteList[T any](w io.Writer, items []T, total, limit, offset int) error`.

- [ ] **Step 1: Write the failing test**

```go
func TestWriteErrorEnvelope(t *testing.T) {
    var b bytes.Buffer
    WriteError(&b, "not_found", "no such observation")
    if b.String() != `{"ok":false,"error":{"code":"not_found","message":"no such observation"}}`+"\n" { t.Fatal(b.String()) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/jsonio -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

Marshal with `json.Encoder` (no HTML escaping) and a trailing newline; `Data`/`Error` use `omitempty`.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/jsonio -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/jsonio
git commit -m "feat: JSON envelope helpers"
```

### Task 14: Wire every CLI command

**Files:**
- Create: `cmd/opencode-mem/init.go`, `save.go`, `search.go`, `context.go`, `get.go`, `timeline.go`, `update.go`, `delete.go`, `pin.go`, `session.go`, `prompt.go`, `projects.go`, `stats.go`, `doctor.go`, `output.go`
- Create: `cmd/opencode-mem/cli_test.go`

**Interfaces:**
- Consumes: every store method from Phase 1 and `jsonio`.
- Produces: `func openStore(cmd *cobra.Command) (*store.Store, error)`; `func emit(cmd *cobra.Command, data any, fn func() error) error` (runs `fn`, on `--json` writes the envelope, otherwise calls a human renderer).

- [ ] **Step 1: Write the failing test**

```go
func TestSaveSearchJSONRoundTrip(t *testing.T) {
    dir := t.TempDir()
    run := func(args ...string) string {
        out := &bytes.Buffer{}
        c := newRootCmd(); c.SetArgs(append([]string{"--data-dir", dir}, args...)); c.SetOut(out); c.SetErr(io.Discard)
        if err := c.Execute(); err != nil { t.Fatal(err) }
        return out.String()
    }
    run("save", "--title", "T", "--type", "bugfix", "--content", "C", "--project", "x", "--json")
    out := run("search", "T", "--project", "x", "--json")
    var env struct{ OK bool; Data struct{ Items []struct{ Title string } } }
    json.Unmarshal([]byte(out), &env)
    if !env.OK || len(env.Data.Items) != 1 || env.Data.Items[0].Title != "T" { t.Fatal(out) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./cmd/opencode-mem -run TestSaveSearchJSONRoundTrip -v`
Expected: FAIL.

- [ ] **Step 3: Implement the commands**

`init` calls `cfg.EnsureDir()` and `store.Open`. Each command opens the store via `openStore`, resolves the project (`--project`, else `project.Resolve(cwd)`), and uses `emit`. `save` maps flags to `SaveInput` and auto-fills the session with `DefaultSessionID` unless `--session`/`OPENCODE_MEM_SESSION_ID`. Reads support `--json`. Human renderers: one line per hit (`#id  type  title  (project)`), a detail block for `get`. `doctor` exits 1 when `!report.OK`.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./cmd/opencode-mem -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add cmd/opencode-mem
git commit -m "feat: CLI commands for the memory core"
```

---

## Phase 3 — TypeScript MCP server

### Task 15: MCP scaffold and the CLI/HTTP bridge

**Files:**
- Create: `mcp/package.json`, `mcp/tsconfig.json`, `mcp/src/opencode-mem.ts`, `mcp/src/index.ts`, `mcp/test/bridge.test.ts`

**Interfaces:**
- Produces: `export async function callOpencode-Mem(cmd: string, args: string[], input?: unknown): Promise<{ok: boolean; data?: unknown; error?: {code: string; message: string}}>`; `export function server(): McpServer`.

- [ ] **Step 1: Write the failing test**

```ts
test('maps a non-zero exit to ok:false', async () => {
  process.env.OPENCODE_MEM_BIN = pathToFixture('fail.sh');
  const r = await callOpencode-Mem('search', ['x']);
  assert.equal(r.ok, false);
  assert.equal(r.error?.code, 'not_found');
});
```

Fixture `mcp/test/fixtures/fail.sh` prints `{"ok":false,"error":{"code":"not_found","message":"nope"}}` and exits 1.

- [ ] **Step 2: Run test to verify it fails**

Run: `cd mcp && npm test`
Expected: FAIL (no `callOpencode-Mem`).

- [ ] **Step 3: Implement**

`callOpencode-Mem` spawns `OPENCODE_MEM_BIN` (default `opencode-mem`) with `[...args, '--json']`, passes `input` as flags or stdin per command, parses stdout as JSON, and returns `ok:false` on non-zero exit when the JSON envelope is valid. If `OPENCODE_MEM_URL` is set, map the command to the HTTP route and `fetch` it with the bearer token from `OPENCODE_MEM_TOKEN`. `index.ts` creates `new McpServer({name:'opencode-mem', version:'1.0.0'})`, registers tools, and connects `StdioServerTransport` (per `@modelcontextprotocol/server` docs).

- [ ] **Step 4: Run test to verify it passes**

Run: `cd mcp && npm test`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add mcp/package.json mcp/tsconfig.json mcp/src mcp/test
git commit -m "feat: MCP scaffold and opencode-mem bridge"
```

### Task 16: MCP tools, batch 1

**Files:**
- Create: `mcp/src/tools.ts`, `mcp/test/tools.test.ts`

**Interfaces:**
- Consumes: `callOpencode-Mem`.
- Produces: `export function registerTools(server: McpServer): void`.

- [ ] **Step 1: Write the failing test**

```ts
test('mem_save rejects an empty title', async () => {
  const r = await callTool('mem_save', { title: '', type: 'bugfix', content: 'x' });
  assert.equal(r.isError, true);
});
```

- [ ] **Step 2: Run test to verify it fails**

Run: `cd mcp && npm test`
Expected: FAIL.

- [ ] **Step 3: Implement**

Register with `server.registerTool(name, {description, inputSchema}, handler)` using `zod/v4` schemas for `mem_save`, `mem_search`, `mem_context`, `mem_get_observation`, `mem_update`, `mem_delete`. Handlers map args to `callOpencode-Mem` invocations and return `{content:[{type:'text', text: JSON.stringify(data)}]}` or `{content:[...], isError:true}`.

- [ ] **Step 4: Run test to verify it passes**

Run: `cd mcp && npm test`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add mcp/src/tools.ts mcp/test/tools.test.ts
git commit -m "feat: MCP tools batch 1"
```

### Task 17: MCP tools, batch 2 and agent setup docs

**Files:**
- Modify: `mcp/src/tools.ts`
- Create: `docs/MCP-SETUP.md`

**Interfaces:**
- Produces: the remaining tools: `mem_pin`, `mem_unpin`, `mem_save_prompt`, `mem_search_prompts`, `mem_session_start`, `mem_session_end`, `mem_session_summary`, `mem_stats`, `mem_list_projects`, `mem_judge`, `mem_compare`, `mem_suggest_topic_key`, `mem_doctor`.

- [ ] **Step 1: Write the failing test**

```ts
test('mem_judge forwards relation and confidence', async () => {
  const r = await callTool('mem_judge', { source_id: 1, target_id: 2, relation: 'supersedes', confidence: 0.9 });
  assert.match(r.content[0].text, /supersedes/);
});
```

- [ ] **Step 2: Run test to verify it fails**

Run: `cd mcp && npm test`
Expected: FAIL.

- [ ] **Step 3: Implement**

Same registration pattern; enum-validate `relation` with `z.enum([...])`. `docs/MCP-SETUP.md` documents the `mcpServers` config from the spec, `OPENCODE_MEM_BIN`, `OPENCODE_MEM_URL`/`OPENCODE_MEM_TOKEN`, and the Termux install commands.

- [ ] **Step 4: Run test to verify it passes**

Run: `cd mcp && npm test`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add mcp/src/tools.ts mcp/test docs/MCP-SETUP.md
git commit -m "feat: MCP tools batch 2 and setup docs"
```

---

## Phase 4 — HTTP server and daemon

### Task 18: HTTP server, auth and health

**Files:**
- Create: `internal/server/server.go`, `internal/server/auth.go`, `internal/server/server_test.go`

**Interfaces:**
- Produces: `func New(cfg config.Config, st *store.Store) http.Handler`; `func LoadOrCreateToken(path string) (string, error)`.

- [ ] **Step 1: Write the failing test**

```go
func TestHealthIsPublicAndOthersRequireToken(t *testing.T) {
    h := New(testConfig(t), openTestStore(t))
    if w := do(h, "GET", "/health", ""); w.Code != 200 { t.Fatalf("health %d", w.Code) }
    if w := do(h, "GET", "/stats", ""); w.Code != 401 { t.Fatalf("stats %d", w.Code) }
    if w := do(h, "GET", "/stats", "test-token"); w.Code != 200 { t.Fatalf("stats with token %d", w.Code) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/server -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

`LoadOrCreateToken` reads or generates a 32-byte hex token with `os.WriteFile(path, token, 0o600)`. `New` builds a `http.ServeMux`, wraps it with `RequireToken` (constant-time compare of `Authorization: Bearer`), leaves `/health` open, and returns `{status:"ok", version, db, fts}` there.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/server -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/server
git commit -m "feat: HTTP server with bearer auth and health"
```

### Task 19: HTTP handlers for the memory API

**Files:**
- Create: `internal/server/handlers.go`, `internal/server/handlers_test.go`
- Create: `cmd/opencode-mem/serve.go`

**Interfaces:**
- Consumes: every store method.
- Produces: routes from the spec; `opencode-mem serve --addr 127.0.0.1:0 --foreground`.

- [ ] **Step 1: Write the failing test**

```go
func TestPostObservationThenSearch(t *testing.T) {
    h := New(testConfig(t), openTestStore(t))
    body := `{"title":"T","type":"bugfix","content":"C","project":"x"}`
    if w := do(h, "POST", "/observations", "test-token", body); w.Code != 201 { t.Fatalf("%d %s", w.Code, w.Body) }
    w := do(h, "GET", "/observations?q=T&project=x", "test-token")
    if w.Code != 200 || !strings.Contains(w.Body.String(), `"title":"T"`) { t.Fatalf("%s", w.Body) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/server -run TestPostObservation -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

Decode JSON bodies, call the store, write the `jsonio` envelope with the right status (`201` create, `404` not found, `400` bad request, `409` conflict). `serve` binds `--addr`, writes `server.json` (`{url,pid,started_at}`) atomically, and blocks until SIGINT/SIGTERM with graceful shutdown.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/server -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/server cmd/opencode-mem/serve.go
git commit -m "feat: HTTP memory API and serve command"
```

### Task 20: Daemon lifecycle

**Files:**
- Create: `internal/daemon/daemon.go`, `internal/daemon/daemon_test.go`, `cmd/opencode-mem/daemon.go`

**Interfaces:**
- Produces: `type Status struct { Running bool; PID int; URL string; Uptime, DBSize string }`; `func Start(cfg config.Config) (Status, error)`; `func Stop(cfg config.Config) error`; `func StatusOf(cfg config.Config) (Status, error)`.

- [ ] **Step 1: Write the failing test**

```go
func TestDaemonStartStatusStop(t *testing.T) {
    cfg := testConfig(t)
    st, err := Start(cfg)
    if err != nil || !st.Running { t.Fatalf("%+v %v", st, err) }
    defer Stop(cfg)
    if again, _ := Start(cfg); again.PID != st.PID { t.Fatal("double start must be a no-op") }
    if err := Stop(cfg); err != nil { t.Fatal(err) }
    if s, _ := StatusOf(cfg); s.Running { t.Fatal("still running") }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/daemon -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

`Start` re-execs `os.Executable()` with `serve --foreground`, detached (`Setsid`), redirecting stdout/stderr to `daemon.log`; writes `daemon.pid`; polls `/health` up to 5s. `Stop` sends SIGTERM, waits up to 5s, removes the pidfile. `StatusOf` checks the pid is alive (`signal 0`), reads `server.json`, and stats the DB. Stale pidfiles are removed.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/daemon -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/daemon cmd/opencode-mem/daemon.go
git commit -m "feat: daemon lifecycle"
```

### Task 21: MCP HTTP mode

**Files:**
- Modify: `mcp/src/opencode-mem.ts`
- Create: `mcp/test/http-bridge.test.ts`

**Interfaces:**
- Consumes: `callOpencode-Mem`.

- [ ] **Step 1: Write the failing test**

```ts
test('uses HTTP when OPENCODE_MEM_URL is set', async () => {
  const srv = await startFakeServer(); // returns http://127.0.0.1:port and records requests
  process.env.OPENCODE_MEM_URL = srv.url; process.env.OPENCODE_MEM_TOKEN = 't';
  await callOpencode-Mem('search', ['T'], { project: 'x' });
  assert.equal(srv.requests[0].path, '/observations?q=T&project=x');
});
```

- [ ] **Step 2: Run test to verify it fails**

Run: `cd mcp && npm test`
Expected: FAIL.

- [ ] **Step 3: Implement**

A command→(method,path) map; query params built from args; `fetch` with `Authorization: Bearer $OPENCODE_MEM_TOKEN`; same envelope returned.

- [ ] **Step 4: Run test to verify it passes**

Run: `cd mcp && npm test`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add mcp/src/opencode-mem.ts mcp/test/http-bridge.test.ts
git commit -m "feat: MCP HTTP mode"
```

---

## Phase 5 — Sync and backup

### Task 22: Sync identity and mutation journal

**Files:**
- Create: `internal/store/syncjournal.go`, `internal/store/syncjournal_test.go`

**Interfaces:**
- Produces: `func NewSyncID() string`; `func (s *Store) enqueueMutation(ctx, tx *sql.Tx, entity, entityKey, op string, payload []byte) error`; `func (s *Store) PendingMutations(ctx, limit int) ([]Mutation, error)`; `func (s *Store) AckMutations(ctx, seqs []int64) error`; `type Mutation struct { Seq int64; Entity, EntityKey, Op, Payload, OccurredAt string }`.

- [ ] **Step 1: Write the failing test**

```go
func TestSaveEnqueuesMutation(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"})
    m, _ := s.PendingMutations(ctx, 10)
    if len(m) != 1 || m[0].Entity != "observation" || m[0].Op != "upsert" { t.Fatalf("%+v", m) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestSaveEnqueues -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

Add a `sync_id TEXT UNIQUE` column to observations/prompts/sessions (in the base schema, since no released DB exists yet) and `sync_mutations`/`sync_chunks`/`sync_delete_tombstones` tables from the spec. Every write path (save, update, delete, pin, prompt) calls `enqueueMutation` inside its transaction with the row JSON as payload. Deletes enqueue `op='delete'` and write a tombstone.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestSaveEnqueues -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/syncjournal.go internal/store/syncjournal_test.go internal/store/schema.go
git commit -m "feat: sync identity and mutation journal"
```

### Task 23: Export chunks

**Files:**
- Create: `internal/store/export.go`, `internal/store/export_test.go`, `cmd/opencode-mem/sync.go`

**Interfaces:**
- Produces: `type Manifest struct { Version int; Chunks []ChunkMeta }`; `type ChunkMeta struct { ID string; SHA256 string; Count int; FromSeq, ToSeq int64 }`; `func (s *Store) Export(ctx context.Context, dir string) (Manifest, error)`.

- [ ] **Step 1: Write the failing test**

```go
func TestExportWritesManifestAndChunks(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"})
    m, err := s.Export(ctx, t.TempDir())
    if err != nil || len(m.Chunks) != 1 { t.Fatalf("%+v %v", m, err) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestExport -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

Group pending mutations into chunks of at most 500; each chunk is gzipped JSONL written to `chunks/<id>.jsonl.gz` where `id` is the first 12 hex of the sha256 of the content; the manifest lists them. Write both atomically (temp file + rename). `opencode-mem export --out <dir>`.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestExport -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/export.go internal/store/export_test.go cmd/opencode-mem/sync.go
git commit -m "feat: chunked export"
```

### Task 24: Import (idempotent, tombstones, conflicts)

**Files:**
- Modify: `internal/store/export.go`
- Create: `internal/store/import.go`, `internal/store/import_test.go`

**Interfaces:**
- Produces: `type ImportResult struct { ChunksApplied, ChunksSkipped, RowsUpserted, RowsDeleted, Conflicts int }`; `func (s *Store) Import(ctx context.Context, dir string) (ImportResult, error)`.

- [ ] **Step 1: Write the failing test**

```go
func TestImportIsIdempotent(t *testing.T) {
    src, dst := openTestStore(t), openTestStore(t)
    ctx := context.Background()
    src.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"})
    dir := t.TempDir()
    src.Export(ctx, dir)
    a, _ := dst.Import(ctx, dir)
    b, _ := dst.Import(ctx, dir)
    if a.RowsUpserted != 1 || b.RowsUpserted != 0 || b.ChunksSkipped != 1 { t.Fatalf("%+v %+v", a, b) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestImport -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

For each manifest chunk not in `sync_chunks`: stream lines, upsert by `sync_id` (compare `updated_at`, keep the loser as a version, count a conflict), apply delete tombstones, then record the chunk in `sync_chunks` and ack the source sequences. Everything in one transaction per chunk. `opencode-mem import --from <dir>`.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestImport -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/import.go internal/store/import_test.go internal/store/export.go
git commit -m "feat: idempotent import with tombstones and conflicts"
```

### Task 25: Backup and restore

**Files:**
- Create: `internal/store/backup.go`, `internal/store/backup_test.go`, `cmd/opencode-mem/backup.go`

**Interfaces:**
- Produces: `func (s *Store) Backup(ctx context.Context, path string) error`; `func (s *Store) Restore(ctx context.Context, path string) error`.

- [ ] **Step 1: Write the failing test**

```go
func TestBackupRestoreRoundTrip(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"})
    f := filepath.Join(t.TempDir(), "b.db")
    s.Backup(ctx, f)
    d := openTestStore(t)
    d.Restore(ctx, f)
    hits, _, _ := d.SearchObservations(ctx, SearchQuery{Text: "t", Project: "x", Limit: 5})
    if len(hits) != 1 { t.Fatalf("%d", len(hits)) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestBackupRestore -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

Backup uses `VACUUM INTO ?` for a consistent snapshot. Restore opens the file read-only, validates `user_version <= SchemaVersion`, then copies tables inside one transaction (or replaces the DB file after closing the store; the CLI path closes the store first).

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/store -run TestBackupRestore -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store/backup.go internal/store/backup_test.go cmd/opencode-mem/backup.go
git commit -m "feat: backup and restore"
```

---

## Phase 6 — Cloud

### Task 26: Remotes and cloud server

**Files:**
- Create: `internal/cloud/cloud.go`, `internal/cloud/cloud_test.go`, `cmd/opencode-mem/remote.go`, `cmd/opencode-mem/cloud.go`
- Modify: `internal/config/config.go` (remotes file)

**Interfaces:**
- Produces: `type Remote struct { Name, URL, Token string }`; `func LoadRemotes(path string) ([]Remote, error)`; `func SaveRemotes(path string, rs []Remote) error`; `func Handler(st *store.Store, token string) http.Handler`.

- [ ] **Step 1: Write the failing test**

```go
func TestCloudPushPullBetweenStores(t *testing.T) {
    local, remote := openTestStore(t), openTestStore(t)
    ctx := context.Background()
    local.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"})
    srv := httptest.NewServer(Handler(remote, "tok"))
    defer srv.Close()
    if err := Push(ctx, local, Remote{URL: srv.URL, Token: "tok"}); err != nil { t.Fatal(err) }
    if err := Pull(ctx, local, Remote{URL: srv.URL, Token: "tok"}); err != nil { t.Fatal(err) }
    var n int; remote.DB.QueryRow(`SELECT count(*) FROM observations`).Scan(&n)
    if n != 1 { t.Fatalf("remote %d", n) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/cloud -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

Remotes live in `remotes.json` (name→url/token). `Handler` exposes `POST /sync/push` (accepts a manifest+chunks tarball or chunk list), `GET /sync/pull?since=`, and `/health`, with bearer auth. `opencode-mem remote add|list|remove`, `opencode-mem cloud serve --addr --db`, `opencode-mem cloud enroll`.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/cloud -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/cloud cmd/opencode-mem/remote.go cmd/opencode-mem/cloud.go internal/config
git commit -m "feat: cloud remotes and remote server"
```

### Task 27: Push/pull and autosync status

**Files:**
- Create: `internal/sync/sync.go`, `internal/sync/sync_test.go`
- Modify: `cmd/opencode-mem/sync.go`, `cmd/opencode-mem/daemon.go`

**Interfaces:**
- Produces: `func Push(ctx context.Context, st *store.Store, r cloud.Remote) error`; `func Pull(ctx context.Context, st *store.Store, r cloud.Remote) error`; `type SyncStatus struct { State, LastSuccess, LastError string; NextRetry string }`; `func (s *Store) SyncStatus(ctx, remote string) (SyncStatus, error)`.

- [ ] **Step 1: Write the failing test**

```go
func TestPushMarksMutationsAcked(t *testing.T) {
    st, remote := openTestStore(t), openTestStore(t)
    ctx := context.Background()
    st.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"})
    srv := httptest.NewServer(cloud.Handler(remote, "tok")); defer srv.Close()
    r := cloud.Remote{URL: srv.URL, Token: "tok"}
    sync.Push(ctx, st, r)
    if m, _ := st.PendingMutations(ctx, 10); len(m) != 0 { t.Fatalf("still pending: %d", len(m)) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/sync -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

Push exports to a temp dir, uploads each chunk (skipping ones the remote reports as present), acks on 2xx. Pull fetches the remote manifest since the last pulled seq, imports into a temp dir through `store.Import`. `sync_state` records lifecycle, failures, backoff. Daemon autosync ticks every 30s when enrolled, with exponential backoff (30s→30m). `opencode-mem sync status` prints the `SyncStatus`.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/sync -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/sync cmd/opencode-mem/sync.go cmd/opencode-mem/daemon.go
git commit -m "feat: push/pull and autosync status"
```

---

## Phase 7 — TUI

### Task 28: TUI skeleton with search and recent views

**Files:**
- Create: `internal/tui/app.go`, `internal/tui/app_test.go`, `cmd/opencode-mem/tui.go`

**Interfaces:**
- Produces: `type Model struct { ... }`; `func New(st *store.Store, project string) Model`; `func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd)`; `func (m Model) View() string`; `func Run(st *store.Store, project string) error`.

- [ ] **Step 1: Write the failing test**

```go
func TestSearchViewListsHits(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "auth bug", Content: "c", Scope: "project"})
    m := New(s, "x")
    m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
    m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("auth")})
    if !strings.Contains(m.View(), "auth bug") { t.Fatal(m.View()) }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/tui -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

Bubbletea model with a view enum (`search`, `recent`, `detail`, `stats`), a text input for search, a list of hits rendered with lipgloss. `/` focuses search, `esc` clears, `q` quits. `Run` uses `tea.NewProgram(m, tea.WithAltScreen())`.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/tui -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/tui cmd/opencode-mem/tui.go
git commit -m "feat: TUI search and recent views"
```

### Task 29: TUI detail, stats and actions

**Files:**
- Modify: `internal/tui/app.go`
- Create: `internal/tui/views.go`, `internal/tui/views_test.go`

**Interfaces:**
- Consumes: `Model`.

- [ ] **Step 1: Write the failing test**

```go
func TestEnterOpensDetailAndPinToggles(t *testing.T) {
    s := openTestStore(t); ctx := context.Background()
    a, _ := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "body", Scope: "project"})
    m := New(s, "x"); m.load()
    m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
    if !strings.Contains(m.View(), "body") { t.Fatal(m.View()) }
    m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
    d, _ := s.GetObservation(ctx, a.ID)
    if !d.Pinned { t.Fatal("not pinned") }
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=0 go test ./internal/tui -run TestEnterOpens -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

Detail view shows content, versions and relations; `t` switches to the timeline; `d` asks for confirmation then soft-deletes; `p` toggles pin. Stats view renders `store.Stats`. Every write goes through the same store methods as the CLI.

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=0 go test ./internal/tui -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/tui
git commit -m "feat: TUI detail, stats and actions"
```

---

## Phase 8 — Packaging

### Task 30: Termux build script, README and end-to-end check

**Files:**
- Create: `scripts/build-termux.sh`, `README.md`, `Makefile`

- [ ] **Step 1: Write the failing check**

```sh
test -x scripts/build-termux.sh || echo "MISSING"
```

- [ ] **Step 2: Run it to see it fail**

Run: `sh -c 'test -x scripts/build-termux.sh || echo MISSING'`
Expected: `MISSING`.

- [ ] **Step 3: Implement**

`build-termux.sh`: `set -eu`; checks `go`, `node`, `npm`; `CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/opencode-mem ./cmd/opencode-mem`; `(cd mcp && npm ci && npm run build)`; then runs `bin/opencode-mem init` and `bin/opencode-mem doctor` against a temp data dir. README covers install, MCP config, daemon, sync, TUI, and the architecture diagram from the spec.

- [ ] **Step 4: Run it to verify it passes**

Run: `./scripts/build-termux.sh && CGO_ENABLED=0 go test ./... && (cd mcp && npm test)`
Expected: build succeeds, all tests PASS, `doctor` reports OK.

- [ ] **Step 5: Commit**

```bash
git add scripts README.md Makefile
git commit -m "chore: Termux build script and docs"
```

---

## Self-review notes

- Spec coverage: every CLI command and MCP tool from the spec maps to a task (core in 4–14, MCP in 15–17, HTTP/daemon in 18–21, sync/cloud in 22–27, TUI in 28–29, packaging in 30).
- Interfaces are named once and reused: `SaveInput`/`SaveResult` (Task 5), `SearchQuery`/`SearchHit` (Task 7), `Manifest`/`ChunkMeta` (Task 23), `ImportResult` (Task 24), `Remote` (Task 26).
- Deferred by the spec and not planned: the Go MCP fallback (`opencode-mem mcp`), embeddings.
