package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gentleman-programming/opencode-mem/internal/config"
)

// testConfig returns a Config pointing at a fresh temporary data directory.
func testConfig(t *testing.T) config.Config {
	t.Helper()
	dir := t.TempDir()
	return config.Config{
		DataDir:        dir,
		DBPath:         filepath.Join(dir, "opencode-mem.db"),
		TokenPath:      filepath.Join(dir, "token"),
		ServerInfoPath: filepath.Join(dir, "server.json"),
		PIDPath:        filepath.Join(dir, "daemon.pid"),
		LogPath:        filepath.Join(dir, "daemon.log"),
		RemotesPath:    filepath.Join(dir, "remotes.json"),
	}
}

// openTestStore opens a Store on a temporary directory and closes it at the
// end of the test.
func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(testConfig(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

// v1SchemaSQL is the pre-sync schema: the memory tables without sync_id
// columns and no sync_* tables, stamped user_version = 1. It is what a real v1
// database looks like, as opposed to a current database with one table dropped.
const v1SchemaSQL = `
CREATE TABLE sessions (
    id TEXT PRIMARY KEY, project TEXT, directory TEXT,
    started_at TEXT, ended_at TEXT, summary TEXT
);
CREATE TABLE observations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT NOT NULL, type TEXT NOT NULL, title TEXT NOT NULL, content TEXT NOT NULL,
    project TEXT, scope TEXT NOT NULL DEFAULT 'project', topic_key TEXT, normalized_hash TEXT,
    revision_count INTEGER NOT NULL DEFAULT 1, duplicate_count INTEGER NOT NULL DEFAULT 1,
    last_seen_at TEXT, pinned INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at TEXT NOT NULL DEFAULT (datetime('now')),
    deleted_at TEXT, review_after TEXT, superseded_by INTEGER
);
CREATE TABLE observation_versions (
    id INTEGER PRIMARY KEY, observation_id INTEGER, title TEXT, content TEXT,
    version INTEGER, created_at TEXT
);
CREATE TABLE user_prompts (
    id INTEGER PRIMARY KEY, session_id TEXT, content TEXT, project TEXT, created_at TEXT
);
CREATE TABLE memory_relations (
    id INTEGER PRIMARY KEY, source_id INTEGER, target_id INTEGER, relation TEXT,
    confidence REAL, judgment_status TEXT DEFAULT 'pending', created_at TEXT
);
PRAGMA user_version = 1;
`

// createV1Database writes a true v1 database with one row in each of the three
// tables that gained a sync_id in v2, and returns its path.
func createV1Database(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "v1.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(v1SchemaSQL); err != nil {
		t.Fatalf("create v1 schema: %v", err)
	}
	for _, stmt := range []string{
		`INSERT INTO sessions(id, project) VALUES('s1', 'x')`,
		`INSERT INTO observations(session_id, type, title, content, project, scope)
		 VALUES('s1', 'bugfix', 'v1 memory', 'kept across migration', 'x', 'project')`,
		`INSERT INTO user_prompts(session_id, content, project) VALUES('s1', 'v1 prompt', 'x')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("seed v1 database: %v", err)
		}
	}
	return path
}

// TestOpenMigratesTrueV1Database checks the v1 -> v2 upgrade adds the sync_id
// columns, keeps the existing rows, and stamps the new version.
func TestOpenMigratesTrueV1Database(t *testing.T) {
	cfg := testConfig(t)
	src := createV1Database(t)
	if err := copyBackupFile(src, cfg.DBPath); err != nil {
		t.Fatal(err)
	}

	s, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open v1 database: %v", err)
	}
	defer s.Close()

	for _, table := range []string{"sessions", "observations", "user_prompts"} {
		var n int
		if err := s.DB.QueryRow(
			`SELECT count(*) FROM pragma_table_info(?) WHERE name = 'sync_id'`, table,
		).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("%s.sync_id missing after migration", table)
		}
	}
	var v, observations, prompts, sessions int
	if err := s.DB.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != SchemaVersion {
		t.Errorf("user_version = %d, want %d", v, SchemaVersion)
	}
	for _, q := range []struct {
		sql string
		dst *int
	}{
		{`SELECT count(*) FROM observations WHERE title = 'v1 memory'`, &observations},
		{`SELECT count(*) FROM user_prompts WHERE content = 'v1 prompt'`, &prompts},
		{`SELECT count(*) FROM sessions WHERE id = 's1'`, &sessions},
	} {
		if err := s.DB.QueryRow(q.sql).Scan(q.dst); err != nil {
			t.Fatal(err)
		}
	}
	if observations != 1 || prompts != 1 || sessions != 1 {
		t.Errorf("migrated rows: observations=%d prompts=%d sessions=%d, want 1 each",
			observations, prompts, sessions)
	}

	// A migrated store must be writable through the sync-aware save path.
	res, err := s.SaveObservation(context.Background(), SaveInput{
		SessionID: "s1", Project: "x", Type: "bugfix", Title: "after", Content: "migration", Scope: "project",
	})
	if err != nil {
		t.Fatalf("save after migration: %v", err)
	}
	var syncID sql.NullString
	if err := s.DB.QueryRow(`SELECT sync_id FROM observations WHERE id = ?`, res.ID).Scan(&syncID); err != nil {
		t.Fatal(err)
	}
	if !syncID.Valid || syncID.String == "" {
		t.Error("new observation after migration has no sync_id")
	}
}

func TestOpenCreatesSchemaAndFTSTables(t *testing.T) {
	s := openTestStore(t)
	var n int
	if err := s.DB.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name IN ('observations','observations_fts','prompts_fts')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("expected 3 tables, got %d", n)
	}
}

func TestOpenRefusesFutureSchema(t *testing.T) {
	cfg := testConfig(t)
	s, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = Open(cfg)
	if err == nil {
		t.Fatal("expected refusal for future schema")
	}
	if !strings.Contains(err.Error(), "newer than this binary") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestOpenStampsSchemaVersionAndIsIdempotent(t *testing.T) {
	cfg := testConfig(t)
	s, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var v int
	if err := s.DB.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != SchemaVersion {
		t.Fatalf("user_version = %d, want %d", v, SchemaVersion)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopening an up-to-date database must succeed and leave the version alone.
	s2, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	if err := s2.DB.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != SchemaVersion {
		t.Fatalf("user_version after reopen = %d, want %d", v, SchemaVersion)
	}
}

func TestOpenSetsConnectionPragmas(t *testing.T) {
	s := openTestStore(t)
	var journal string
	var busyTimeout, foreignKeys, synchronous int
	if err := s.DB.QueryRow(`PRAGMA journal_mode`).Scan(&journal); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow(`PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow(`PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow(`PRAGMA synchronous`).Scan(&synchronous); err != nil {
		t.Fatal(err)
	}
	if journal != "wal" {
		t.Errorf("journal_mode = %q, want wal", journal)
	}
	if busyTimeout != 5000 {
		t.Errorf("busy_timeout = %d, want 5000", busyTimeout)
	}
	if foreignKeys != 1 {
		t.Errorf("foreign_keys = %d, want 1", foreignKeys)
	}
	if synchronous != 1 { // 1 == NORMAL
		t.Errorf("synchronous = %d, want 1 (NORMAL)", synchronous)
	}
}

// TestConcurrentWritersWaitInsteadOfFailing exercises the busy timeout with two
// independent connections writing to the same database at once. It inserts
// rows directly because the save API lives in a later task.
func TestConcurrentWritersWaitInsteadOfFailing(t *testing.T) {
	cfg := testConfig(t)
	a, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	insert := func(s *Store, title string) {
		defer wg.Done()
		_, err := s.DB.Exec(
			`INSERT INTO observations(session_id, type, title, content, project, scope) VALUES(?, ?, ?, ?, ?, ?)`,
			"manual-save-x", "bugfix", title, "c", "x", "project",
		)
		errs <- err
	}
	for i := 0; i < 10; i++ {
		wg.Add(2)
		go insert(a, fmt.Sprint(i))
		go insert(b, fmt.Sprint(100+i))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("writer failed: %v", err)
		}
	}

	var n int
	if err := a.DB.QueryRow(`SELECT count(*) FROM observations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 20 {
		t.Fatalf("expected 20 observations, got %d", n)
	}
}

func TestFTSTriggersKeepIndexInSync(t *testing.T) {
	s := openTestStore(t)

	count := func(table, query string) int {
		t.Helper()
		var n int
		if err := s.DB.QueryRow(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s MATCH ?`, table, table), query).Scan(&n); err != nil {
			t.Fatalf("%s match %q: %v", table, query, err)
		}
		return n
	}

	res, err := s.DB.Exec(`INSERT INTO observations(session_id, type, title, content) VALUES('s', 'bugfix', 'hello world', 'the quick brown fox')`)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if n := count("observations_fts", "quick"); n != 1 {
		t.Fatalf("after insert: %d matches, want 1", n)
	}

	if _, err := s.DB.Exec(`UPDATE observations SET content = 'lazy dog' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if n := count("observations_fts", "quick"); n != 0 {
		t.Fatalf("after update: stale %d matches for old content", n)
	}
	if n := count("observations_fts", "lazy"); n != 1 {
		t.Fatalf("after update: %d matches for new content, want 1", n)
	}

	if _, err := s.DB.Exec(`DELETE FROM observations WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if n := count("observations_fts", "lazy"); n != 0 {
		t.Fatalf("after delete: %d matches, want 0", n)
	}

	// The prompt index is kept in sync the same way.
	if _, err := s.DB.Exec(`INSERT INTO user_prompts(session_id, content) VALUES('s', 'remember the milk')`); err != nil {
		t.Fatal(err)
	}
	if n := count("prompts_fts", "milk"); n != 1 {
		t.Fatalf("prompts after insert: %d matches, want 1", n)
	}
	if _, err := s.DB.Exec(`DELETE FROM user_prompts`); err != nil {
		t.Fatal(err)
	}
	if n := count("prompts_fts", "milk"); n != 0 {
		t.Fatalf("prompts after delete: %d matches, want 0", n)
	}
}
