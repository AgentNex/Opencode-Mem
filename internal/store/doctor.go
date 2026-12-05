package store

import (
	"context"
	"fmt"
	"strings"
)

// DoctorReport is the result of a health check of the database.
type DoctorReport struct {
	OK            bool
	SchemaVersion int
	Integrity     string
	FTSOK         bool
	Problems      []string
}

// Doctor checks the database for corruption, schema drift, broken full-text
// indexes and orphaned version rows. A report with OK=false still returns no
// error: the problem is described in Problems.
func (s *Store) Doctor(ctx context.Context) (DoctorReport, error) {
	r := DoctorReport{Integrity: "unknown", Problems: []string{}}
	problem := func(format string, a ...any) {
		r.Problems = append(r.Problems, fmt.Sprintf(format, a...))
	}

	var version int
	if err := s.DB.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return r, fmt.Errorf("doctor: read schema version: %w", err)
	}
	r.SchemaVersion = version
	if version != SchemaVersion {
		problem("schema version %d, want %d", version, SchemaVersion)
	}

	integrity, err := s.integrityCheck(ctx)
	if err != nil {
		return r, err
	}
	r.Integrity = integrity
	if integrity != "ok" {
		problem("integrity check: %s", integrity)
	}

	r.FTSOK = true
	for _, table := range []string{"observations_fts", "prompts_fts"} {
		if err := s.ftsQueryable(ctx, table); err != nil {
			r.FTSOK = false
			problem("fts %s: %v", table, err)
		}
	}

	var orphans int
	if err := s.DB.QueryRowContext(ctx,
		`SELECT count(*) FROM observation_versions v
		 LEFT JOIN observations o ON o.id = v.observation_id
		 WHERE o.id IS NULL`).Scan(&orphans); err != nil {
		return r, fmt.Errorf("doctor: count orphaned versions: %w", err)
	}
	if orphans > 0 {
		problem("%d orphaned observation version(s)", orphans)
	}

	r.OK = len(r.Problems) == 0
	return r, nil
}

// integrityCheck runs PRAGMA integrity_check and folds its result rows into one
// string ("ok" when the database is healthy).
func (s *Store) integrityCheck(ctx context.Context) (string, error) {
	rows, err := s.DB.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return "", fmt.Errorf("doctor: integrity check: %w", err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "", fmt.Errorf("doctor: integrity check: %w", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("doctor: integrity check: %w", err)
	}
	if len(lines) == 0 {
		return "", nil
	}
	return strings.Join(lines, "; "), nil
}

// ftsQueryable verifies that an FTS table exists, can be read and can answer a
// MATCH query. table is always one of the two known names, never user input.
func (s *Store) ftsQueryable(ctx context.Context, table string) error {
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		return err
	}
	if err := s.DB.QueryRowContext(ctx,
		`SELECT count(*) FROM `+table+` WHERE `+table+` MATCH ?`, "opencode-mem").Scan(&n); err != nil {
		return err
	}
	return nil
}
