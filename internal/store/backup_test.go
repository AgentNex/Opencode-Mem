package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupRestoreRoundTrip(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "b.db")
	if err := s.Backup(ctx, f); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	d := openTestStore(t)
	if err := d.Restore(ctx, f); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	hits, _, err := d.SearchObservations(ctx, SearchQuery{Text: "t", Project: "x", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("%d", len(hits))
	}
}

func TestRestoreRebuildsFullTextIndex(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "s1", Project: "x", Type: "discovery", Title: "FTS", Content: "the quick brown fox", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "b.db")
	if err := s.Backup(ctx, f); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	d := openTestStore(t)
	if err := d.Restore(ctx, f); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	hits, _, err := d.SearchObservations(ctx, SearchQuery{Text: "quick", Project: "x", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("after restore: %d FTS hits, want 1", len(hits))
	}
}

func TestRestoreReplacesExistingData(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "s1", Project: "x", Type: "bugfix", Title: "kept", Content: "from backup", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "b.db")
	if err := s.Backup(ctx, f); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	d := openTestStore(t)
	if _, err := d.SaveObservation(ctx, SaveInput{SessionID: "s2", Project: "x", Type: "bugfix", Title: "stale", Content: "only in destination", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Restore(ctx, f); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	hits, _, err := d.SearchObservations(ctx, SearchQuery{Text: "kept", Project: "x", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("restored rows: got %d hits for backed-up memory, want 1", len(hits))
	}
	stale, _, err := d.SearchObservations(ctx, SearchQuery{Text: "stale", Project: "x", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 0 {
		t.Fatalf("restored rows: got %d hits for destination-only memory, want 0", len(stale))
	}
}

func TestRestoreRefusesNewerSchema(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.DB.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "b.db")
	if err := s.Backup(ctx, f); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	d := openTestStore(t)
	err := d.Restore(ctx, f)
	if err == nil {
		t.Fatal("expected restore of a newer schema to fail")
	}
	if !strings.Contains(err.Error(), "newer than this binary") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRestoreRefusesZeroByteFile(t *testing.T) {
	s := backupSeedLiveStore(t)
	f := filepath.Join(t.TempDir(), "empty.db")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(context.Background(), f); err == nil {
		t.Fatal("expected restore of a zero-byte file to fail")
	}
	backupAssertLiveIntact(t, s)
}

func TestRestoreRefusesForeignSQLiteFile(t *testing.T) {
	s := backupSeedLiveStore(t)
	f := filepath.Join(t.TempDir(), "foreign.db")
	db, err := sql.Open("sqlite", f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE foo(x)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, SchemaVersion)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	err = s.Restore(context.Background(), f)
	if err == nil {
		t.Fatal("expected restore of a foreign SQLite file to fail")
	}
	if !strings.Contains(err.Error(), "missing table") {
		t.Fatalf("unexpected error: %v", err)
	}
	backupAssertLiveIntact(t, s)
}

func TestRestoreMigratesOlderSchema(t *testing.T) {
	ctx := context.Background()
	f := createV1Database(t)

	d := openTestStore(t)
	if err := d.Restore(ctx, f); err != nil {
		t.Fatalf("Restore of a v1 backup: %v", err)
	}
	hits, _, err := d.SearchObservations(ctx, SearchQuery{Text: "migration", Project: "x", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("restored rows: got %d hits for the v1 memory, want 1", len(hits))
	}
	if _, err := d.SyncStatus(ctx, "origin"); err != nil {
		t.Fatalf("sync_state after restore: %v", err)
	}
}

// TestRestoreKeepsSyncIdentityAndBookkeeping pins what a backup must carry for
// replication to continue: restored rows keep their sync_id (so the next write
// journals a real entity key) and sync_state keeps its remote's state/cursor.
func TestRestoreKeepsSyncIdentityAndBookkeeping(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	in := SaveInput{SessionID: "s1", Project: "x", Type: "bugfix", Title: "identity", Content: "survives restore", Scope: "project"}
	res, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	var syncID string
	if err := s.DB.QueryRow(`SELECT COALESCE(sync_id, '') FROM observations WHERE id = ?`, res.ID).Scan(&syncID); err != nil {
		t.Fatal(err)
	}
	if syncID == "" {
		t.Fatal("saved observation has no sync_id")
	}
	if err := s.RecordSyncSuccess(ctx, "origin"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPullCursor(ctx, "origin", 7); err != nil {
		t.Fatal(err)
	}

	f := filepath.Join(t.TempDir(), "b.db")
	if err := s.Backup(ctx, f); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	d := openTestStore(t)
	if err := d.Restore(ctx, f); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	var restored string
	if err := d.DB.QueryRow(`SELECT COALESCE(sync_id, '') FROM observations WHERE id = ?`, res.ID).Scan(&restored); err != nil {
		t.Fatal(err)
	}
	if restored != syncID {
		t.Fatalf("restored sync_id = %q, want %q", restored, syncID)
	}
	if st, err := d.SyncStatus(ctx, "origin"); err != nil {
		t.Fatal(err)
	} else if st.State != "ok" {
		t.Fatalf("restored sync state = %q, want ok", st.State)
	}
	if cursor, err := d.PullCursor(ctx, "origin"); err != nil {
		t.Fatal(err)
	} else if cursor != 7 {
		t.Fatalf("restored pull cursor = %d, want 7", cursor)
	}

	// Saving the same memory again dedupes into the restored row; the journaled
	// entity key must be that row's sync_id, never empty.
	if _, err := d.SaveObservation(ctx, in); err != nil {
		t.Fatal(err)
	}
	muts, err := d.PendingMutations(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(muts) == 0 {
		t.Fatal("no journaled mutation after the save")
	}
	last := muts[len(muts)-1]
	if last.EntityKey == "" {
		t.Fatal("journaled entity_key is empty after restore")
	}
	if last.EntityKey != syncID {
		t.Fatalf("journaled entity_key = %q, want the restored sync_id %q", last.EntityKey, syncID)
	}
}

func TestRestoreRefusesMissingTable(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	f := filepath.Join(t.TempDir(), "b.db")
	if err := s.Backup(ctx, f); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	db, err := sql.Open("sqlite", f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE memory_relations`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	d := backupSeedLiveStore(t)
	err = d.Restore(ctx, f)
	if err == nil {
		t.Fatal("expected restore of a backup missing a table to fail")
	}
	if !strings.Contains(err.Error(), `missing table "memory_relations"`) {
		t.Fatalf("unexpected error: %v", err)
	}
	backupAssertLiveIntact(t, d)
}

func TestRestoreWritesSafetySnapshot(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "s1", Project: "x", Type: "bugfix", Title: "from-backup", Content: "restored", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "b.db")
	if err := s.Backup(ctx, f); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	d := openTestStore(t)
	if _, err := d.SaveObservation(ctx, SaveInput{SessionID: "s2", Project: "x", Type: "bugfix", Title: "before-restore", Content: "live", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Restore(ctx, f); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	snapshot := PreRestoreSnapshotPath(d.Cfg)
	if _, err := os.Stat(snapshot); err != nil {
		t.Fatalf("safety snapshot: %v", err)
	}
	snapCfg := d.Cfg
	snapCfg.DBPath = snapshot
	snap, err := Open(snapCfg)
	if err != nil {
		t.Fatalf("open safety snapshot: %v", err)
	}
	defer snap.Close()
	hits, _, err := snap.SearchObservations(ctx, SearchQuery{Text: "before-restore", Project: "x", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("safety snapshot: got %d hits for pre-restore memory, want 1", len(hits))
	}
}

// backupSeedLiveStore opens a store holding one observation that a refused
// restore must not touch.
func backupSeedLiveStore(t *testing.T) *Store {
	t.Helper()
	s := openTestStore(t)
	if _, err := s.SaveObservation(context.Background(), SaveInput{
		SessionID: "live", Project: "x", Type: "bugfix", Title: "live-memory", Content: "still here", Scope: "project",
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

// backupAssertLiveIntact checks the seeded observation survived and that no
// safety snapshot was written for a refused restore.
func backupAssertLiveIntact(t *testing.T, s *Store) {
	t.Helper()
	hits, _, err := s.SearchObservations(context.Background(), SearchQuery{Text: "live-memory", Project: "x", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("live data: got %d hits, want 1", len(hits))
	}
	if _, err := os.Stat(PreRestoreSnapshotPath(s.Cfg)); err == nil {
		t.Fatal("refused restore must not write a safety snapshot")
	}
}
