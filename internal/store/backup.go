package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

// backupTables lists the content tables copied by Restore in dependency order.
// The FTS indexes are not copied: they are rebuilt from the content afterwards.
var backupTables = []string{
	"sessions",
	"observations",
	"observation_versions",
	"user_prompts",
	"memory_relations",
}

// backupColumns lists the columns copied from each table. Explicit lists mean a
// backup whose layout drifted fails loudly instead of mis-mapping values
// positionally.
var backupColumns = map[string][]string{
	"sessions":             {"id", "project", "directory", "started_at", "ended_at", "summary"},
	"observations":         {"id", "session_id", "type", "title", "content", "project", "scope", "topic_key", "normalized_hash", "revision_count", "duplicate_count", "last_seen_at", "pinned", "created_at", "updated_at", "deleted_at", "review_after", "superseded_by"},
	"observation_versions": {"id", "observation_id", "title", "content", "version", "created_at"},
	"user_prompts":         {"id", "session_id", "content", "project", "created_at"},
	"memory_relations":     {"id", "source_id", "target_id", "relation", "confidence", "judgment_status", "created_at"},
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
	if err := validateBackupFile(ctx, path); err != nil {
		return err
	}

	// Keep a copy of the current database before touching it, so a restore
	// made by mistake can itself be undone.
	if err := os.Remove(snapshot); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("restore: remove old safety snapshot %s: %w", snapshot, err)
	}
	if _, err := s.DB.ExecContext(ctx, `VACUUM INTO ?`, snapshot); err != nil {
		return fmt.Errorf("restore: write safety snapshot %s: %w", snapshot, err)
	}

	if _, err := s.DB.ExecContext(ctx, `ATTACH DATABASE ? AS backup`, path); err != nil {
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

	for i := len(backupTables) - 1; i >= 0; i-- {
		if _, err := tx.ExecContext(ctx, `DELETE FROM main.`+backupTables[i]); err != nil {
			return fmt.Errorf("restore from %s: clear %s: %w", path, backupTables[i], err)
		}
	}

	for _, table := range backupTables {
		cols := strings.Join(backupColumns[table], ", ")
		stmt := fmt.Sprintf(`INSERT INTO main.%s(%s) SELECT %s FROM backup.%s`, table, cols, cols, table)
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("restore from %s: copy %s: %w", path, table, err)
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
// database at exactly this binary's schema version, with every content table.
func validateBackupFile(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return fmt.Errorf("restore from %s: open: %w", path, err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("restore from %s: read schema version: %w", path, err)
	}
	if version != SchemaVersion {
		if version > SchemaVersion {
			return fmt.Errorf("backup schema is newer than this binary (have %d, want %d); upgrade opencode-mem", version, SchemaVersion)
		}
		return fmt.Errorf("restore from %s: unsupported schema version %d (want %d); is this an opencode-mem backup?", path, version, SchemaVersion)
	}

	for _, table := range backupTables {
		var n int
		if err := db.QueryRowContext(ctx,
			`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table,
		).Scan(&n); err != nil {
			return fmt.Errorf("restore from %s: inspect schema: %w", path, err)
		}
		if n == 0 {
			return fmt.Errorf("restore from %s: not an opencode-mem backup: missing table %q", path, table)
		}
	}
	return nil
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
