package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// DefaultSessionID is the session id used for saves that are not tied to a
// running agent session.
func DefaultSessionID(project string) string {
	return "manual-save-" + project
}

// EnsureSession creates the session id if it does not exist yet and refreshes
// its project, returning the id.
func (s *Store) EnsureSession(ctx context.Context, id, project, dir string) (string, error) {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO sessions(id, project, directory, sync_id) VALUES(?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET project = excluded.project`,
		id, project, dir, NewSyncID(),
	)
	if err != nil {
		return "", fmt.Errorf("ensure session %s: %w", id, err)
	}
	return id, nil
}

// StartSession creates a new session with a unique id and returns it.
func (s *Store) StartSession(ctx context.Context, project, dir string) (string, error) {
	for attempt := 0; attempt < 5; attempt++ {
		id, err := newSessionID()
		if err != nil {
			return "", err
		}
		res, err := s.DB.ExecContext(ctx,
			`INSERT INTO sessions(id, project, directory, started_at, sync_id) VALUES(?, ?, ?, datetime('now'), ?) ON CONFLICT(id) DO NOTHING`,
			id, project, dir, NewSyncID(),
		)
		if err != nil {
			return "", fmt.Errorf("start session: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return "", fmt.Errorf("start session: %w", err)
		}
		if n == 1 {
			return id, nil
		}
	}
	return "", fmt.Errorf("start session: could not generate a unique id")
}

// EndSession marks the session as finished.
func (s *Store) EndSession(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sessions SET ended_at = datetime('now') WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("end session %s: %w", id, err)
	}
	return nil
}

// SummarizeSession stores a summary for the session.
func (s *Store) SummarizeSession(ctx context.Context, id, summary string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sessions SET summary = ? WHERE id = ?`, summary, id)
	if err != nil {
		return fmt.Errorf("summarize session %s: %w", id, err)
	}
	return nil
}

// newSessionID returns sess-<unixnano>-<4 random hex>.
func newSessionID() (string, error) {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	return fmt.Sprintf("sess-%d-%s", time.Now().UnixNano(), hex.EncodeToString(b[:])), nil
}
