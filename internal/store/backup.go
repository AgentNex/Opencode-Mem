package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
)

// backupTables lists the content tables copied by Restore in dependency order.
// The FTS indexes are not copied: they are rebuilt from the content afterwards.
var backupTables = []string{
	"sessions",
	"observations",
	"observation_versions",
	"user_prompts",
	"memory_relations",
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
// It validates the file read-only first, then copies every content table in a
// single transaction and rebuilds the full-text indexes. The store stays usable
// throughout; a failed restore leaves the existing data untouched.
func (s *Store) Restore(ctx context.Context, path string) error {
	if backupSamePath(path, s.Cfg.DBPath) {
		return nil
	}
	if err := validateBackupFile(ctx, path); err != nil {
		return err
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
		ok, err := backupHasTable(ctx, tx, table)
		if err != nil {
			return fmt.Errorf("restore from %s: inspect %s: %w", path, table, err)
		}
		if !ok {
			continue
		}
		stmt := `INSERT INTO main.` + table + ` SELECT * FROM backup.` + table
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

// validateBackupFile opens path read-only and refuses a database written by a
// newer schema than this binary understands.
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
	if version > SchemaVersion {
		return fmt.Errorf("backup schema is newer than this binary (have %d, want %d); upgrade opencode-mem", version, SchemaVersion)
	}
	return nil
}

// backupHasTable reports whether the attached backup contains table.
func backupHasTable(ctx context.Context, tx *sql.Tx, table string) (bool, error) {
	var n int
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) FROM backup.sqlite_master WHERE type = 'table' AND name = ?`, table,
	).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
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
