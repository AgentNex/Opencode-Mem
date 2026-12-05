// Package store owns the SQLite database: opening it with the right pragmas,
// migrating its schema, and (in later files) every memory operation.
package store

import (
	"database/sql"
	"fmt"

	"github.com/gentleman-programming/opencode-mem/internal/config"
	_ "modernc.org/sqlite"
)

// Store is an open connection to the memory database.
type Store struct {
	DB  *sql.DB
	Cfg config.Config
}

// Open opens (creating if needed) the database at cfg.DBPath, applies the
// connection pragmas and migrates the schema to SchemaVersion.
func Open(cfg config.Config) (*Store, error) {
	if err := cfg.EnsureDir(); err != nil {
		return nil, err
	}
	dsn := "file:" + cfg.DBPath +
		"?_pragma=journal_mode(WAL)" +
		"&_pragma=busy_timeout(5000)" +
		"&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(NORMAL)" +
		// Take the write lock when a transaction begins instead of on its first
		// write: a deferred transaction that reads and then writes can fail with
		// SQLITE_BUSY (or race another process into a duplicate) when a second
		// process holds the write lock.
		"&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", cfg.DBPath, err)
	}
	// One connection per Store keeps writes deterministic; separate processes
	// still coordinate through SQLite's WAL and busy timeout.
	db.SetMaxOpenConns(1)

	s := &Store{DB: db, Cfg: cfg}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying database handle.
func (s *Store) Close() error {
	return s.DB.Close()
}

// migrate brings the database up to SchemaVersion. It refuses to touch a
// database written by a newer binary and applies the DDL in one transaction.
func (s *Store) migrate() error {
	var version int
	if err := s.DB.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version > SchemaVersion {
		return fmt.Errorf("database schema is newer than this binary (have %d, want %d); upgrade opencode-mem", version, SchemaVersion)
	}
	if version == SchemaVersion {
		return nil
	}

	tx, err := s.DB.Begin()
	if err != nil {
		return fmt.Errorf("begin migration: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec(schemaSQL); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, SchemaVersion)); err != nil {
		return fmt.Errorf("stamp schema version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration: %w", err)
	}
	return nil
}
