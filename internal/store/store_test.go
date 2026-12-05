package store

import (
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
