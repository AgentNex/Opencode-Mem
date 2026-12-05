package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// upsertTopic saves an observation that carries a topic key. A live row for the
// same project, scope and topic key is updated in place: its previous
// title/content is archived in observation_versions, its revision is bumped and
// a self-referencing supersedes relation records the event. Without a live row
// the observation is inserted like any other save. The caller owns the
// transaction; upsertTopic commits it.
func (s *Store) upsertTopic(ctx context.Context, tx *sql.Tx, in SaveInput) (SaveResult, error) {
	hash := NormalizedHash(in.Type, in.Title, in.Content)

	var id int64
	var oldTitle, oldContent string
	var revisions, duplicates int
	err := tx.QueryRowContext(ctx,
		`SELECT id, title, content, revision_count, duplicate_count FROM observations
		 WHERE topic_key = ? AND COALESCE(project, '') = ? AND scope = ? AND deleted_at IS NULL
		 ORDER BY updated_at DESC, id DESC LIMIT 1`,
		in.TopicKey, in.Project, in.Scope,
	).Scan(&id, &oldTitle, &oldContent, &revisions, &duplicates)

	switch {
	case errors.Is(err, sql.ErrNoRows):
		res, err := tx.ExecContext(ctx,
			`INSERT INTO observations(session_id, type, title, content, project, scope, topic_key, normalized_hash, last_seen_at, created_at, updated_at, review_after, sync_id)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, datetime('now'), datetime('now'), datetime('now'), datetime('now', ?), ?)`,
			in.SessionID, in.Type, in.Title, in.Content, in.Project, in.Scope, in.TopicKey, hash, reviewAfterArg(in.Type), NewSyncID(),
		)
		if err != nil {
			return SaveResult{}, fmt.Errorf("save observation: topic insert: %w", err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return SaveResult{}, fmt.Errorf("save observation: topic insert: %w", err)
		}
		if err := s.enqueueObservation(ctx, tx, id, "upsert"); err != nil {
			return SaveResult{}, err
		}
		if err := tx.Commit(); err != nil {
			return SaveResult{}, fmt.Errorf("save observation: commit: %w", err)
		}
		return SaveResult{ID: id, Action: "created", RevisionCount: 1, DuplicateCount: 1}, nil

	case err != nil:
		return SaveResult{}, fmt.Errorf("save observation: topic lookup: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO observation_versions(observation_id, title, content, version, created_at)
		 VALUES(?, ?, ?, ?, datetime('now'))`,
		id, oldTitle, oldContent, revisions,
	); err != nil {
		return SaveResult{}, fmt.Errorf("save observation: archive version %d: %w", id, err)
	}
	// Title, type and hash move together with the content so the row stays
	// internally consistent: the topic row represents the latest revision.
	// COALESCE keeps a review_after that was set explicitly (by an import or a
	// direct write) instead of replacing it with the new revision's default.
	if _, err := tx.ExecContext(ctx,
		`UPDATE observations
		 SET title = ?, type = ?, content = ?, normalized_hash = ?, revision_count = revision_count + 1,
		     last_seen_at = datetime('now'), updated_at = datetime('now'),
		     review_after = COALESCE(review_after, datetime('now', ?))
		 WHERE id = ?`,
		in.Title, in.Type, in.Content, hash, reviewAfterArg(in.Type), id,
	); err != nil {
		return SaveResult{}, fmt.Errorf("save observation: update topic %d: %w", id, err)
	}
	// The update happens in place, so the supersede event is recorded as a
	// self-relation. One row per observation is enough: repeated updates must
	// not accumulate identical relations.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO memory_relations(source_id, target_id, relation, confidence, judgment_status, created_at)
		 SELECT ?, ?, 'supersedes', 1.0, 'resolved', datetime('now')
		 WHERE NOT EXISTS (
		     SELECT 1 FROM memory_relations
		     WHERE source_id = ? AND target_id = ? AND relation = 'supersedes'
		 )`,
		id, id, id, id,
	); err != nil {
		return SaveResult{}, fmt.Errorf("save observation: supersede relation %d: %w", id, err)
	}
	if err := s.enqueueObservation(ctx, tx, id, "upsert"); err != nil {
		return SaveResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return SaveResult{}, fmt.Errorf("save observation: commit: %w", err)
	}
	return SaveResult{ID: id, Action: "updated", RevisionCount: revisions + 1, DuplicateCount: duplicates}, nil
}
