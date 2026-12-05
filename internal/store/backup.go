package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/gentleman-programming/opencode-mem/internal/config"
)

// PreRestoreSnapshotName is the file name of the safety snapshot Restore
// writes into the data directory before replacing the live database.
const PreRestoreSnapshotName = "pre-restore.db"

// PreRestoreSnapshotPath returns where Restore saves the live database before
// restoring from a backup.
func PreRestoreSnapshotPath(cfg config.Config) string {
	return filepath.Join(cfg.DataDir, PreRestoreSnapshotName)
}

// backupContentTables lists the memory tables copied by Restore in dependency
// order. The FTS indexes are not copied: they are rebuilt from the content
// afterwards.
var backupContentTables = []string{
	"sessions",
	"observations",
	"observation_versions",
	"user_prompts",
	"memory_relations",
}

// backupSyncTables lists the replication bookkeeping copied along with the
// content: the journal, its tombstones, imported chunks and per-remote state.
// A restored store must keep the sync identity of its rows, or the next write
// journals an empty entity key, and must keep its cursors, or a pull replays.
var backupSyncTables = []string{
	"sync_state",
	"sync_chunks",
	"sync_mutations",
	"sync_delete_tombstones",
}

// backupColumns lists the columns copied from each table. Explicit lists mean a
// backup whose layout drifted fails loudly instead of mis-mapping values
// positionally.
var backupColumns = map[string][]string{
	"sessions":               {"id", "project", "directory", "started_at", "ended_at", "summary", "sync_id"},
	"observations":           {"id", "session_id", "type", "title", "content", "project", "scope", "topic_key", "normalized_hash", "revision_count", "duplicate_count", "last_seen_at", "pinned", "created_at", "updated_at", "deleted_at", "review_after", "superseded_by", "sync_id"},
	"observation_versions":   {"id", "observation_id", "title", "content", "version", "created_at"},
	"user_prompts":           {"id", "session_id", "content", "project", "created_at", "sync_id"},
	"memory_relations":       {"id", "source_id", "target_id", "relation", "confidence", "judgment_status", "created_at"},
	"sync_state":             {"remote", "state", "failures", "last_success", "last_error", "next_retry", "pull_cursor", "updated_at"},
	"sync_chunks":            {"id", "sha256", "count", "from_seq", "to_seq", "imported_at"},
	"sync_mutations":         {"seq", "entity", "entity_key", "op", "payload", "occurred_at", "acked_at"},
	"sync_delete_tombstones": {"entity", "entity_key", "deleted_at"},
}

// Backup writes a consistent snapshot of the database to path using SQLite's
// VACUUM INTO. The snapshot is a plain database file that can be moved or
// restored later; path must not already exist.
func (s *Store) Backup(ctx context.Context, path string) error {
	if _, err := s.DB.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return fmt.Errorf("backup to %s: %w", path, err)
	}
	return nil
}

// Restore replaces the contents of the open store with the database at path.
// It validates the file read-only first, snapshots the live database, then
// copies every content table in a single transaction and rebuilds the
// full-text indexes. The store stays usable throughout; a failed restore
// leaves the existing data untouched.
func (s *Store) Restore(ctx context.Context, path string) error {
	if backupSamePath(path, s.Cfg.DBPath) {
		return nil
	}
	snapshot := PreRestoreSnapshotPath(s.Cfg)
	if backupSamePath(path, snapshot) {
		return fmt.Errorf("restore from %s: refusing to restore from the pre-restore snapshot path", path)
	}
	version, err := validateBackupFile(ctx, path)
	if err != nil {
		return err
	}

	// An older backup is migrated forward first: copy it aside, let the normal
	// migration path bring it to SchemaVersion, and restore from that copy.
	source := path
	if version < SchemaVersion {
		migrated, cleanup, err := migrateBackupCopy(ctx, path)
		if err != nil {
			return err
		}
		defer cleanup()
		source = migrated
	}

	// Keep a copy of the current database before touching it, so a restore
	// made by mistake can itself be undone.
	if err := os.Remove(snapshot); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("restore: remove old safety snapshot %s: %w", snapshot, err)
	}
	if _, err := s.DB.ExecContext(ctx, `VACUUM INTO ?`, snapshot); err != nil {
		return fmt.Errorf("restore: write safety snapshot %s: %w", snapshot, err)
	}

	if _, err := s.DB.ExecContext(ctx, `ATTACH DATABASE ? AS backup`, source); err != nil {
		return fmt.Errorf("restore from %s: attach: %w", path, err)
	}
	attached := true
	defer func() {
		if attached {
			// Best effort: the connection may be failing, but leaving the
			// database attached would poison every later query.
			_, _ = s.DB.ExecContext(context.Background(), `DETACH DATABASE backup`)
		}
	}()

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("restore from %s: begin: %w", path, err)
	}
	defer tx.Rollback()

	for i := len(backupSyncTables) - 1; i >= 0; i-- {
		if _, err := tx.ExecContext(ctx, `DELETE FROM main.`+backupSyncTables[i]); err != nil {
			return fmt.Errorf("restore from %s: clear %s: %w", path, backupSyncTables[i], err)
		}
	}
	for i := len(backupContentTables) - 1; i >= 0; i-- {
		if _, err := tx.ExecContext(ctx, `DELETE FROM main.`+backupContentTables[i]); err != nil {
			return fmt.Errorf("restore from %s: clear %s: %w", path, backupContentTables[i], err)
		}
	}

	for _, tables := range [][]string{backupContentTables, backupSyncTables} {
		for _, table := range tables {
			cols := strings.Join(backupColumns[table], ", ")
			stmt := fmt.Sprintf(`INSERT INTO main.%s(%s) SELECT %s FROM backup.%s`, table, cols, cols, table)
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("restore from %s: copy %s: %w", path, table, err)
			}
		}
	}

	// Keep the AUTOINCREMENT counter in step with the restored rows.
	if _, err := tx.ExecContext(ctx,
		`UPDATE sqlite_sequence SET seq = COALESCE((SELECT max(id) FROM observations), 0) WHERE name = 'observations'`,
	); err != nil {
		return fmt.Errorf("restore from %s: reset sequence: %w", path, err)
	}

	// The triggers already index the inserted rows, but a rebuild also clears
	// any stale index entries left in the destination.
	for _, stmt := range []string{
		`INSERT INTO observations_fts(observations_fts) VALUES('rebuild')`,
		`INSERT INTO prompts_fts(prompts_fts) VALUES('rebuild')`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("restore from %s: rebuild index: %w", path, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("restore from %s: commit: %w", path, err)
	}
	if _, err := s.DB.ExecContext(ctx, `DETACH DATABASE backup`); err != nil {
		return fmt.Errorf("restore from %s: detach: %w", path, err)
	}
	attached = false
	return nil
}

// validateBackupFile opens path read-only and requires it to be an opencode-mem
// database no newer than this binary's schema, with every content table. It
// returns the schema version found so Restore can migrate an older one.
func validateBackupFile(ctx context.Context, path string) (int, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return 0, fmt.Errorf("restore from %s: open: %w", path, err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return 0, fmt.Errorf("restore from %s: read schema version: %w", path, err)
	}
	if version > SchemaVersion {
		return version, fmt.Errorf("backup schema is newer than this binary (have %d, want %d); upgrade opencode-mem", version, SchemaVersion)
	}

	// The sync tables arrived with v2; an older backup is migrated forward
	// before it is restored, so it only has to carry the content tables.
	required := append([]string{}, backupContentTables...)
	if version >= 2 {
		required = append(required, backupSyncTables...)
	}
	for _, table := range required {
		var n int
		if err := db.QueryRowContext(ctx,
			`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table,
		).Scan(&n); err != nil {
			return version, fmt.Errorf("restore from %s: inspect schema: %w", path, err)
		}
		if n == 0 {
			return version, fmt.Errorf("restore from %s: not an opencode-mem backup: missing table %q", path, table)
		}
	}
	return version, nil
}

// migrateBackupCopy copies an older backup into a temporary data directory and
// opens it through the normal migration path, returning the migrated database
// path. The caller must call cleanup when done.
func migrateBackupCopy(ctx context.Context, path string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "opencode-mem-restore-*")
	if err != nil {
		return "", nil, fmt.Errorf("restore from %s: create temp dir: %w", path, err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }

	dst := filepath.Join(dir, "backup.db")
	if err := copyBackupFile(path, dst); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("restore from %s: %w", path, err)
	}
	// Open runs the same migrations as a live database, so a v1 backup gains
	// every table and index a current one has. Close checkpoints the WAL back
	// into the file before it is attached.
	st, err := Open(config.Config{DataDir: dir, DBPath: dst})
	if err != nil {
		cleanup()
		return "", nil, fmt.Errorf("restore from %s: migrate: %w", path, err)
	}
	if err := st.Close(); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("restore from %s: migrate: %w", path, err)
	}
	return dst, cleanup, nil
}

// copyBackupFile copies src to dst, creating dst with owner-only permissions.
func copyBackupFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open backup: %w", err)
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create migrated backup: %w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return fmt.Errorf("copy backup: %w", err)
	}
	return out.Close()
}

// backupSamePath reports whether a and b name the same file path.
func backupSamePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	aa, err := filepath.Abs(a)
	if err != nil {
		return false
	}
	bb, err := filepath.Abs(b)
	if err != nil {
		return false
	}
	return aa == bb
}
