package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"
)

// Mutation is one entry of the local sync journal: a write that a remote still
// has to receive. EntityKey is the row's stable sync_id, not its local row id,
// so a mutation stays meaningful after the row is deleted or re-imported.
type Mutation struct {
	Seq        int64
	Entity     string
	EntityKey  string
	Op         string
	Payload    string
	OccurredAt string
}

// syncIDFallback counts ids handed out when crypto/rand is unavailable.
var syncIDFallback uint64

// NewSyncID returns a fresh random UUID (v4) used as a row's stable identity
// across stores.
func NewSyncID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand is guaranteed on supported platforms; keep callers
		// running rather than panicking if it ever fails.
		binary.BigEndian.PutUint64(b[:8], uint64(time.Now().UnixNano()))
		binary.BigEndian.PutUint64(b[8:], atomic.AddUint64(&syncIDFallback, 1))
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// rowQuerier is the subset of *sql.DB and *sql.Tx the payload loaders need.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// mutationObservation is the JSON payload journaled for an observation write.
// Nullable columns are pointers so a NULL round-trips as JSON null instead of
// collapsing to an empty string: import gets the whole row, not a lossy copy.
type mutationObservation struct {
	SyncID         string  `json:"sync_id"`
	SessionID      string  `json:"session_id"`
	Type           string  `json:"type"`
	Title          string  `json:"title"`
	Content        string  `json:"content"`
	Project        *string `json:"project"`
	Scope          string  `json:"scope"`
	TopicKey       *string `json:"topic_key"`
	NormalizedHash *string `json:"normalized_hash"`
	RevisionCount  int     `json:"revision_count"`
	DuplicateCount int     `json:"duplicate_count"`
	LastSeenAt     *string `json:"last_seen_at"`
	Pinned         bool    `json:"pinned"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
	DeletedAt      *string `json:"deleted_at"`
	ReviewAfter    *string `json:"review_after"`
	SupersededBy   *int64  `json:"superseded_by"`
}

// nullString turns a scanned SQL NULL into a JSON null-able pointer.
func nullString(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

// nullInt64 turns a scanned SQL NULL into a JSON null-able pointer.
func nullInt64(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	n := v.Int64
	return &n
}

// loadObservationMutation reads one observation row through q and returns its
// sync id and JSON payload.
func loadObservationMutation(ctx context.Context, q rowQuerier, id int64) (string, []byte, error) {
	var p mutationObservation
	var project, topicKey, hash, lastSeen, deletedAt, reviewAfter sql.NullString
	var supersededBy sql.NullInt64
	var pinned int

	err := q.QueryRowContext(ctx,
		`SELECT COALESCE(sync_id, ''), session_id, type, title, content, project, scope,
		        topic_key, normalized_hash, revision_count, duplicate_count, last_seen_at, pinned,
		        created_at, updated_at, deleted_at, review_after, superseded_by
		 FROM observations WHERE id = ?`, id,
	).Scan(&p.SyncID, &p.SessionID, &p.Type, &p.Title, &p.Content, &project, &p.Scope,
		&topicKey, &hash, &p.RevisionCount, &p.DuplicateCount, &lastSeen, &pinned,
		&p.CreatedAt, &p.UpdatedAt, &deletedAt, &reviewAfter, &supersededBy)
	if err != nil {
		return "", nil, fmt.Errorf("load observation %d for sync: %w", id, err)
	}
	p.Project = nullString(project)
	p.TopicKey = nullString(topicKey)
	p.NormalizedHash = nullString(hash)
	p.LastSeenAt = nullString(lastSeen)
	p.Pinned = pinned != 0
	p.DeletedAt = nullString(deletedAt)
	p.ReviewAfter = nullString(reviewAfter)
	p.SupersededBy = nullInt64(supersededBy)

	payload, err := json.Marshal(p)
	if err != nil {
		return "", nil, fmt.Errorf("encode observation %d for sync: %w", id, err)
	}
	return p.SyncID, payload, nil
}

// mutationPrompt is the JSON payload journaled for a prompt write. As with
// observations, nullable columns stay pointers so NULL and empty differ.
type mutationPrompt struct {
	SyncID    string  `json:"sync_id"`
	SessionID *string `json:"session_id"`
	Content   *string `json:"content"`
	Project   *string `json:"project"`
	CreatedAt *string `json:"created_at"`
}

// loadPromptMutation reads one prompt row through q and returns its sync id and
// JSON payload.
func loadPromptMutation(ctx context.Context, q rowQuerier, id int64) (string, []byte, error) {
	var p mutationPrompt
	var sessionID, content, project, createdAt sql.NullString
	err := q.QueryRowContext(ctx,
		`SELECT COALESCE(sync_id, ''), session_id, content, project, created_at
		 FROM user_prompts WHERE id = ?`, id,
	).Scan(&p.SyncID, &sessionID, &content, &project, &createdAt)
	if err != nil {
		return "", nil, fmt.Errorf("load prompt %d for sync: %w", id, err)
	}
	p.SessionID = nullString(sessionID)
	p.Content = nullString(content)
	p.Project = nullString(project)
	p.CreatedAt = nullString(createdAt)

	payload, err := json.Marshal(p)
	if err != nil {
		return "", nil, fmt.Errorf("encode prompt %d for sync: %w", id, err)
	}
	return p.SyncID, payload, nil
}

// enqueueMutation appends one journal entry. It must run inside the same
// transaction as the row write it describes, so a rolled-back write never
// leaves a mutation behind.
func (s *Store) enqueueMutation(ctx context.Context, tx *sql.Tx, entity, entityKey, op string, payload []byte) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_mutations(entity, entity_key, op, payload, occurred_at)
		 VALUES(?, ?, ?, ?, datetime('now'))`,
		entity, entityKey, op, string(payload),
	); err != nil {
		return fmt.Errorf("enqueue %s mutation for %s: %w", entity, entityKey, err)
	}
	return nil
}

// enqueueDelete journals a delete and records its tombstone, so a peer learns
// the row was removed rather than inferring it from absence.
func (s *Store) enqueueDelete(ctx context.Context, tx *sql.Tx, entity, entityKey string, payload []byte) error {
	if err := s.enqueueMutation(ctx, tx, entity, entityKey, "delete", payload); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_delete_tombstones(entity, entity_key, deleted_at)
		 VALUES(?, ?, datetime('now'))
		 ON CONFLICT(entity, entity_key) DO UPDATE SET deleted_at = excluded.deleted_at`,
		entity, entityKey,
	); err != nil {
		return fmt.Errorf("record %s tombstone for %s: %w", entity, entityKey, err)
	}
	return nil
}

// enqueueObservation journals an observation write by loading the row's current
// state inside tx.
func (s *Store) enqueueObservation(ctx context.Context, tx *sql.Tx, id int64, op string) error {
	key, payload, err := loadObservationMutation(ctx, tx, id)
	if err != nil {
		return err
	}
	return s.enqueueMutation(ctx, tx, "observation", key, op, payload)
}

// enqueueObservationDelete journals an observation delete plus its tombstone.
func (s *Store) enqueueObservationDelete(ctx context.Context, tx *sql.Tx, id int64) error {
	key, payload, err := loadObservationMutation(ctx, tx, id)
	if err != nil {
		return err
	}
	return s.enqueueDelete(ctx, tx, "observation", key, payload)
}

// PendingMutations returns unacknowledged journal entries in seq order. A
// non-positive limit returns every pending mutation.
func (s *Store) PendingMutations(ctx context.Context, limit int) ([]Mutation, error) {
	if limit <= 0 {
		limit = -1
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT seq, entity, entity_key, op, COALESCE(payload, ''), occurred_at
		 FROM sync_mutations WHERE acked_at IS NULL ORDER BY seq LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("pending mutations: %w", err)
	}
	defer rows.Close()

	out := []Mutation{}
	for rows.Next() {
		var m Mutation
		if err := rows.Scan(&m.Seq, &m.Entity, &m.EntityKey, &m.Op, &m.Payload, &m.OccurredAt); err != nil {
			return nil, fmt.Errorf("pending mutations: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pending mutations: %w", err)
	}
	return out, nil
}

// AckMutations marks the given journal entries as delivered to a remote. A
// missing seq is ignored.
func (s *Store) AckMutations(ctx context.Context, seqs []int64) error {
	if len(seqs) == 0 {
		return nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("ack mutations: begin: %w", err)
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `UPDATE sync_mutations SET acked_at = datetime('now') WHERE seq = ?`)
	if err != nil {
		return fmt.Errorf("ack mutations: prepare: %w", err)
	}
	defer stmt.Close()

	for _, seq := range seqs {
		if _, err := stmt.ExecContext(ctx, seq); err != nil {
			return fmt.Errorf("ack mutation %d: %w", seq, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("ack mutations: commit: %w", err)
	}
	return nil
}
