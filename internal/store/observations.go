package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// dedupeWindow bounds exact dedupe: an identical observation seen within this
// rolling window is merged into the existing row instead of being stored again.
const dedupeWindow = 24 * time.Hour

// SaveInput is one memory to store.
type SaveInput struct {
	SessionID string
	Project   string
	Type      string
	Title     string
	Content   string
	Scope     string
	TopicKey  string
}

// SaveResult reports what a save did: the row it landed on, whether that row was
// created or deduped, and the row's counters after the save.
type SaveResult struct {
	ID             int64
	Action         string // "created", "deduped" or "updated"
	RevisionCount  int
	DuplicateCount int
}

// NormalizedHash fingerprints an observation for exact dedupe: the sha256 of
// its lowercased, whitespace-collapsed type, title and content.
func NormalizedHash(typ, title, content string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(typ+" "+title+" "+content), " "))
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

// SaveObservation stores one observation, merging exact duplicates seen within
// dedupeWindow. The session is ensured, the lookup and the write all happen in a
// single transaction.
func (s *Store) SaveObservation(ctx context.Context, in SaveInput) (SaveResult, error) {
	if in.Scope == "" {
		in.Scope = "project"
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return SaveResult{}, fmt.Errorf("save observation: begin: %w", err)
	}
	defer tx.Rollback()

	// Mirrors EnsureSession, but on the transaction: with a single writer
	// connection, calling s.DB from inside the transaction would deadlock.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sessions(id, project, directory, sync_id) VALUES(?, ?, '', ?) ON CONFLICT(id) DO UPDATE SET project = excluded.project`,
		in.SessionID, in.Project, NewSyncID(),
	); err != nil {
		return SaveResult{}, fmt.Errorf("save observation: ensure session %s: %w", in.SessionID, err)
	}

	if in.TopicKey != "" {
		// A save with a topic key updates the memory for that topic in place
		// instead of inserting or deduping.
		return s.upsertTopic(ctx, tx, in)
	}

	hash := NormalizedHash(in.Type, in.Title, in.Content)
	window := fmt.Sprintf("-%d seconds", int(dedupeWindow.Seconds()))

	var id int64
	var revisions, duplicates int
	err = tx.QueryRowContext(ctx,
		`SELECT id, revision_count, duplicate_count FROM observations
		 WHERE normalized_hash = ? AND COALESCE(project, '') = ? AND scope = ? AND type = ? AND title = ?
		   AND deleted_at IS NULL
		   AND COALESCE(last_seen_at, created_at) >= datetime('now', ?)
		 ORDER BY id DESC LIMIT 1`,
		hash, in.Project, in.Scope, in.Type, in.Title, window,
	).Scan(&id, &revisions, &duplicates)
	switch {
	case err == nil:
		if _, err := tx.ExecContext(ctx,
			`UPDATE observations SET duplicate_count = duplicate_count + 1, last_seen_at = datetime('now'), updated_at = datetime('now') WHERE id = ?`,
			id,
		); err != nil {
			return SaveResult{}, fmt.Errorf("save observation: bump duplicate %d: %w", id, err)
		}
		if err := s.enqueueObservation(ctx, tx, id, "upsert"); err != nil {
			return SaveResult{}, err
		}
		if err := tx.Commit(); err != nil {
			return SaveResult{}, fmt.Errorf("save observation: commit: %w", err)
		}
		return SaveResult{ID: id, Action: "deduped", RevisionCount: revisions, DuplicateCount: duplicates + 1}, nil

	case errors.Is(err, sql.ErrNoRows):
		res, err := tx.ExecContext(ctx,
			`INSERT INTO observations(session_id, type, title, content, project, scope, topic_key, normalized_hash, last_seen_at, created_at, updated_at, review_after, sync_id)
			 VALUES(?, ?, ?, ?, ?, ?, NULL, ?, datetime('now'), datetime('now'), datetime('now'), datetime('now', ?), ?)`,
			in.SessionID, in.Type, in.Title, in.Content, in.Project, in.Scope, hash, reviewAfterArg(in.Type), NewSyncID(),
		)
		if err != nil {
			return SaveResult{}, fmt.Errorf("save observation: insert: %w", err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return SaveResult{}, fmt.Errorf("save observation: insert: %w", err)
		}
		if err := s.enqueueObservation(ctx, tx, id, "upsert"); err != nil {
			return SaveResult{}, err
		}
		if err := tx.Commit(); err != nil {
			return SaveResult{}, fmt.Errorf("save observation: commit: %w", err)
		}
		return SaveResult{ID: id, Action: "created", RevisionCount: 1, DuplicateCount: 1}, nil

	default:
		return SaveResult{}, fmt.Errorf("save observation: lookup duplicate: %w", err)
	}
}
