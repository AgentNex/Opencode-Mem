package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// errObservationNotFound is returned when an operation targets an observation
// that does not exist or has been soft-deleted. It wraps sql.ErrNoRows so
// callers can match either the store sentinel or the database error.
var errObservationNotFound = fmt.Errorf("observation not found: %w", sql.ErrNoRows)

// Version is one archived revision of an observation, written whenever the
// observation's title or content is replaced.
type Version struct {
	ID            int64
	ObservationID int64
	Title         string
	Content       string
	Version       int
	CreatedAt     string
}

// ObservationDetail is a single live observation with its full content, its
// archived versions and its relations.
type ObservationDetail struct {
	SearchHit
	Content   string
	Versions  []Version
	Relations []Relation
	DeletedAt *string
}

// GetObservation returns one live observation with its versions and relations.
// Soft-deleted rows never resolve.
func (s *Store) GetObservation(ctx context.Context, id int64) (ObservationDetail, error) {
	var d ObservationDetail
	var project, topicKey, createdAt, updatedAt, deletedAt sql.NullString

	err := s.DB.QueryRowContext(ctx,
		`SELECT id, type, title, project, scope, topic_key, created_at, updated_at, deleted_at, `+stateExpr+`, content, pinned
		 FROM observations WHERE id = ? AND deleted_at IS NULL`, id,
	).Scan(&d.ID, &d.Type, &d.Title, &project, &d.Scope, &topicKey, &createdAt, &updatedAt, &deletedAt, &d.State, &d.Content, &d.Pinned)
	if errors.Is(err, sql.ErrNoRows) {
		return ObservationDetail{}, errObservationNotFound
	}
	if err != nil {
		return ObservationDetail{}, fmt.Errorf("get observation %d: %w", id, err)
	}
	d.Project = project.String
	d.TopicKey = topicKey.String
	d.CreatedAt = createdAt.String
	d.UpdatedAt = updatedAt.String
	if deletedAt.Valid {
		deleted := deletedAt.String
		d.DeletedAt = &deleted
	}

	versions, err := s.detailVersions(ctx, id)
	if err != nil {
		return ObservationDetail{}, err
	}
	relations, err := s.Relations(ctx, id)
	if err != nil {
		return ObservationDetail{}, err
	}
	d.Versions = versions
	d.Relations = relations
	return d, nil
}

// detailVersions reads every archived revision of an observation, oldest
// first. It fully drains the rows before returning so the single writer
// connection is free for the next query.
func (s *Store) detailVersions(ctx context.Context, id int64) ([]Version, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, observation_id, title, content, version, created_at
		 FROM observation_versions WHERE observation_id = ? ORDER BY version, id`, id)
	if err != nil {
		return nil, fmt.Errorf("versions for %d: %w", id, err)
	}
	defer rows.Close()

	versions := []Version{}
	for rows.Next() {
		var v Version
		var observationID, version sql.NullInt64
		var title, content, createdAt sql.NullString
		if err := rows.Scan(&v.ID, &observationID, &title, &content, &version, &createdAt); err != nil {
			return nil, fmt.Errorf("versions for %d: %w", id, err)
		}
		v.ObservationID = observationID.Int64
		v.Title = title.String
		v.Content = content.String
		v.Version = int(version.Int64)
		v.CreatedAt = createdAt.String
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("versions for %d: %w", id, err)
	}
	return versions, nil
}

// Timeline returns the live observations saved in the same session as id,
// oldest first. An unknown id yields an empty timeline.
func (s *Store) Timeline(ctx context.Context, id int64) ([]SearchHit, error) {
	var sessionID sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT session_id FROM observations WHERE id = ?`, id).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return []SearchHit{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("timeline %d: session: %w", id, err)
	}

	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, type, title, project, scope, topic_key, created_at, updated_at, `+stateExpr+`, substr(content, 1, 160), pinned
		 FROM observations WHERE session_id = ? AND deleted_at IS NULL ORDER BY created_at, id`, sessionID.String)
	if err != nil {
		return nil, fmt.Errorf("timeline %d: %w", id, err)
	}
	defer rows.Close()

	hits := []SearchHit{}
	for rows.Next() {
		var h SearchHit
		var project, topicKey, createdAt, updatedAt, snippet sql.NullString
		if err := rows.Scan(&h.ID, &h.Type, &h.Title, &project, &h.Scope, &topicKey, &createdAt, &updatedAt, &h.State, &snippet, &h.Pinned); err != nil {
			return nil, fmt.Errorf("timeline %d: %w", id, err)
		}
		h.Project = project.String
		h.TopicKey = topicKey.String
		h.CreatedAt = createdAt.String
		h.UpdatedAt = updatedAt.String
		h.Snippet = snippet.String
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("timeline %d: %w", id, err)
	}
	return hits, nil
}

// UpdateObservation replaces an observation's title and content, archiving the
// previous revision first, and returns the updated detail.
func (s *Store) UpdateObservation(ctx context.Context, id int64, title, content string) (ObservationDetail, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return ObservationDetail{}, fmt.Errorf("update observation %d: begin: %w", id, err)
	}
	defer tx.Rollback()

	var typ, oldTitle, oldContent string
	var revisions int
	err = tx.QueryRowContext(ctx,
		`SELECT type, title, content, revision_count FROM observations WHERE id = ? AND deleted_at IS NULL`, id,
	).Scan(&typ, &oldTitle, &oldContent, &revisions)
	if errors.Is(err, sql.ErrNoRows) {
		return ObservationDetail{}, errObservationNotFound
	}
	if err != nil {
		return ObservationDetail{}, fmt.Errorf("update observation %d: load: %w", id, err)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO observation_versions(observation_id, title, content, version, created_at)
		 VALUES(?, ?, ?, ?, datetime('now'))`,
		id, oldTitle, oldContent, revisions,
	); err != nil {
		return ObservationDetail{}, fmt.Errorf("update observation %d: archive version: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE observations
		 SET title = ?, content = ?, normalized_hash = ?, revision_count = revision_count + 1,
		     last_seen_at = datetime('now'), updated_at = datetime('now')
		 WHERE id = ?`,
		title, content, NormalizedHash(typ, title, content), id,
	); err != nil {
		return ObservationDetail{}, fmt.Errorf("update observation %d: write: %w", id, err)
	}
	if err := s.enqueueObservation(ctx, tx, id, "upsert"); err != nil {
		return ObservationDetail{}, err
	}
	if err := tx.Commit(); err != nil {
		return ObservationDetail{}, fmt.Errorf("update observation %d: commit: %w", id, err)
	}
	return s.GetObservation(ctx, id)
}

// DeleteObservation removes an observation. A soft delete stamps deleted_at
// and keeps the row, its versions and its relations; a hard delete removes the
// observation and every dependent row in one transaction. Both journal a delete
// mutation and a tombstone in the same transaction as the row change.
func (s *Store) DeleteObservation(ctx context.Context, id int64, hard bool) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("delete observation %d: begin: %w", id, err)
	}
	defer tx.Rollback()

	if !hard {
		res, err := tx.ExecContext(ctx,
			`UPDATE observations SET deleted_at = datetime('now') WHERE id = ? AND deleted_at IS NULL`, id)
		if err != nil {
			return fmt.Errorf("delete observation %d: %w", id, err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("delete observation %d: %w", id, err)
		} else if n > 0 {
			if err := s.enqueueObservationDelete(ctx, tx, id); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("delete observation %d: commit: %w", id, err)
		}
		return nil
	}

	// Journal the delete before the row disappears: the payload is the row's
	// last known state.
	if err := s.enqueueObservationDelete(ctx, tx, id); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM observation_versions WHERE observation_id = ?`, id); err != nil {
		return fmt.Errorf("delete observation %d: versions: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memory_relations WHERE source_id = ? OR target_id = ?`, id, id); err != nil {
		return fmt.Errorf("delete observation %d: relations: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM observations WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete observation %d: row: %w", id, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("delete observation %d: commit: %w", id, err)
	}
	return nil
}

// SetPinned marks an observation as pinned (or unpinned). Pinned observations
// sort first in context and search results.
func (s *Store) SetPinned(ctx context.Context, id int64, pinned bool) error {
	value := 0
	if pinned {
		value = 1
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("set pinned %d: begin: %w", id, err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`UPDATE observations SET pinned = ? WHERE id = ? AND deleted_at IS NULL`, value, id)
	if err != nil {
		return fmt.Errorf("set pinned %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set pinned %d: %w", id, err)
	}
	if n == 0 {
		return errObservationNotFound
	}
	if err := s.enqueueObservation(ctx, tx, id, "upsert"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("set pinned %d: commit: %w", id, err)
	}
	return nil
}
