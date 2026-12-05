package store

// Sync state: the replication status of each remote, kept beside the journal
// it describes. One row per remote records the last outcome, the error that
// stopped it, when a retry is due, and how far a pull has already read. The
// sync loop (internal/sync) reads and writes it; the CLI reads it for
// `opencode-mem sync status`.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// SyncStatus is the replication state of one remote. Empty timestamp fields
// mean "never".
type SyncStatus struct {
	State       string `json:"state"`
	LastSuccess string `json:"last_success,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	NextRetry   string `json:"next_retry,omitempty"`
}

// syncIdle is the state of a remote that has never synced.
const syncIdle = "idle"

// SyncStatus reads the stored state of remote. A remote that never synced is
// idle, not an error.
func (s *Store) SyncStatus(ctx context.Context, remote string) (SyncStatus, error) {
	var st SyncStatus
	err := s.DB.QueryRowContext(ctx,
		`SELECT state, COALESCE(last_success, ''), COALESCE(last_error, ''), COALESCE(next_retry, '')
		 FROM sync_state WHERE remote = ?`, remote,
	).Scan(&st.State, &st.LastSuccess, &st.LastError, &st.NextRetry)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return SyncStatus{State: syncIdle}, nil
	case err != nil:
		return SyncStatus{}, fmt.Errorf("read sync state for %s: %w", remote, err)
	}
	return st, nil
}

// SyncFailures returns the consecutive failures recorded for remote, used to
// size the next retry's backoff.
func (s *Store) SyncFailures(ctx context.Context, remote string) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT failures FROM sync_state WHERE remote = ?`, remote).Scan(&n)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, nil
	case err != nil:
		return 0, fmt.Errorf("read sync failures for %s: %w", remote, err)
	}
	return n, nil
}

// RecordSyncSuccess marks remote as synced now and clears its error and
// backoff.
func (s *Store) RecordSyncSuccess(ctx context.Context, remote string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.DB.ExecContext(ctx,
		`INSERT INTO sync_state(remote, state, failures, last_success, updated_at)
		 VALUES(?, 'ok', 0, ?, ?)
		 ON CONFLICT(remote) DO UPDATE SET
		     state = 'ok', failures = 0, last_success = excluded.last_success,
		     last_error = NULL, next_retry = NULL, updated_at = excluded.updated_at`,
		remote, now, now,
	); err != nil {
		return fmt.Errorf("record sync success for %s: %w", remote, err)
	}
	return nil
}

// RecordSyncFailure marks remote as failed, keeps the error, and schedules the
// next attempt at nextRetry.
func (s *Store) RecordSyncFailure(ctx context.Context, remote string, cause error, nextRetry time.Time) error {
	now := time.Now().UTC().Format(time.RFC3339)
	msg := ""
	if cause != nil {
		msg = cause.Error()
	}
	if _, err := s.DB.ExecContext(ctx,
		`INSERT INTO sync_state(remote, state, failures, last_error, next_retry, updated_at)
		 VALUES(?, 'error', 1, ?, ?, ?)
		 ON CONFLICT(remote) DO UPDATE SET
		     state = 'error', failures = sync_state.failures + 1,
		     last_error = excluded.last_error, next_retry = excluded.next_retry,
		     updated_at = excluded.updated_at`,
		remote, msg, nextRetry.UTC().Format(time.RFC3339), now,
	); err != nil {
		return fmt.Errorf("record sync failure for %s: %w", remote, err)
	}
	return nil
}

// PullCursor returns the remote journal seq a pull has read up to.
func (s *Store) PullCursor(ctx context.Context, remote string) (int64, error) {
	var n int64
	err := s.DB.QueryRowContext(ctx, `SELECT pull_cursor FROM sync_state WHERE remote = ?`, remote).Scan(&n)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, nil
	case err != nil:
		return 0, fmt.Errorf("read pull cursor for %s: %w", remote, err)
	}
	return n, nil
}

// SetPullCursor records how far a pull has read, so the next one resumes.
func (s *Store) SetPullCursor(ctx context.Context, remote string, cursor int64) error {
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.DB.ExecContext(ctx,
		`INSERT INTO sync_state(remote, pull_cursor, updated_at) VALUES(?, ?, ?)
		 ON CONFLICT(remote) DO UPDATE SET
		     pull_cursor = excluded.pull_cursor, updated_at = excluded.updated_at`,
		remote, cursor, now,
	); err != nil {
		return fmt.Errorf("record pull cursor for %s: %w", remote, err)
	}
	return nil
}
