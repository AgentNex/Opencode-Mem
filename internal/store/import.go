package store

// Import: the other half of sync. It replays an export directory written by
// Export (manifest.json plus content-addressed gzipped JSONL chunks) into this
// store. Import is idempotent: a chunk is applied at most once because its id is
// recorded in sync_chunks together with the source journal range it covered.
//
// Rows are matched by their stable sync_id, never by local row id. When an
// incoming row and a local row share a sync_id, last-writer-wins on updated_at
// decides, and the losing copy is kept in observation_versions instead of being
// discarded. Deletes travel as tombstones: a delete entry removes (or soft
// deletes) the row and records sync_delete_tombstones, and an upsert older than
// an existing tombstone stays deleted.
//
// The manifest is the sole index of an export directory: Import opens exactly
// the chunks it lists and never globs chunks/.

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ImportResult reports what one Import call did. ChunksSkipped counts chunks
// already recorded in sync_chunks; RowsUpserted and RowsDeleted count rows that
// actually changed (no-op writes are not counted); Conflicts counts rows where
// an incoming and a local copy disagreed and updated_at had to decide.
type ImportResult struct {
	ChunksApplied int
	ChunksSkipped int
	RowsUpserted  int
	RowsDeleted   int
	Conflicts     int
}

// Import replays every chunk named by dir/manifest.json that this store has not
// applied yet. Each chunk is applied in its own transaction: either the whole
// chunk lands (rows plus its sync_chunks record) or nothing does.
func (s *Store) Import(ctx context.Context, dir string) (ImportResult, error) {
	var total ImportResult

	manifest, err := readManifest(dir)
	if err != nil {
		return total, err
	}
	if manifest.Version > manifestVersion {
		return total, fmt.Errorf("import: manifest version %d is newer than this binary supports (%d); upgrade opencode-mem", manifest.Version, manifestVersion)
	}

	for _, meta := range manifest.Chunks {
		if err := importValidateChunkID(meta.ID); err != nil {
			return total, err
		}
		applied, delta, err := s.importChunk(ctx, dir, meta)
		if err != nil {
			return total, err
		}
		if !applied {
			total.ChunksSkipped++
			continue
		}
		total.ChunksApplied++
		total.RowsUpserted += delta.RowsUpserted
		total.RowsDeleted += delta.RowsDeleted
		total.Conflicts += delta.Conflicts
	}
	return total, nil
}

// importChunk applies one manifest chunk in a single transaction. It reports
// applied=false when the chunk id is already in sync_chunks.
func (s *Store) importChunk(ctx context.Context, dir string, meta ChunkMeta) (bool, ImportResult, error) {
	var delta ImportResult

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, delta, fmt.Errorf("import chunk %s: begin: %w", meta.ID, err)
	}
	defer tx.Rollback()

	var seen int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM sync_chunks WHERE id = ?`, meta.ID).Scan(&seen)
	switch {
	case err == nil:
		return false, delta, nil
	case !errors.Is(err, sql.ErrNoRows):
		return false, delta, fmt.Errorf("import chunk %s: check applied: %w", meta.ID, err)
	}

	entries, err := importReadChunk(dir, meta)
	if err != nil {
		return false, delta, err
	}
	for _, entry := range entries {
		if err := s.importEntry(ctx, tx, entry, &delta); err != nil {
			return false, delta, fmt.Errorf("import chunk %s: %w", meta.ID, err)
		}
	}

	// Recording the chunk id makes the import idempotent; from_seq/to_seq keep
	// the source journal range so a pull can resume after it.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_chunks(id, sha256, count, from_seq, to_seq) VALUES(?, ?, ?, ?, ?)`,
		meta.ID, meta.SHA256, meta.Count, meta.FromSeq, meta.ToSeq,
	); err != nil {
		return false, delta, fmt.Errorf("import chunk %s: record chunk: %w", meta.ID, err)
	}
	if err := tx.Commit(); err != nil {
		return false, delta, fmt.Errorf("import chunk %s: commit: %w", meta.ID, err)
	}
	return true, delta, nil
}

// importChunkIDPattern is the shape Export gives chunk ids: a lowercase hex
// prefix of the chunk's sha256.
var importChunkIDPattern = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// importValidateChunkID rejects a manifest id that could escape the export
// directory or name an unexpected file. The id is used to build a path, so it
// must be a bare file name, never a path.
func importValidateChunkID(id string) error {
	if id == "" {
		return fmt.Errorf("import: manifest chunk id is empty")
	}
	if strings.ContainsAny(id, `/\`) || filepath.Base(id) != id {
		return fmt.Errorf("import: invalid chunk id %q: must be a bare file name", id)
	}
	if !importChunkIDPattern.MatchString(id) {
		return fmt.Errorf("import: invalid chunk id %q: want 12-64 lowercase hex characters", id)
	}
	return nil
}

// importReadChunk opens exactly the file the manifest names (its id has already
// been validated), verifies the manifest's sha256 over the plain JSONL and
// returns the decoded entries. Nothing is applied if the bytes do not match.
func importReadChunk(dir string, meta ChunkMeta) ([]ExportEntry, error) {
	f, err := os.Open(chunkPath(dir, meta.ID))
	if err != nil {
		return nil, fmt.Errorf("import chunk %s: %w", meta.ID, err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("import chunk %s: decompress: %w", meta.ID, err)
	}
	defer zr.Close()

	hasher := sha256.New()
	tee := io.TeeReader(zr, hasher)
	dec := json.NewDecoder(tee)
	var entries []ExportEntry
	for {
		var entry ExportEntry
		err := dec.Decode(&entry)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("import chunk %s: decode entry %d: %w", meta.ID, len(entries)+1, err)
		}
		entries = append(entries, entry)
	}
	// The decoder may stop at the last value with bytes still unread; hash them
	// so the digest covers the whole chunk.
	if _, err := io.Copy(io.Discard, tee); err != nil {
		return nil, fmt.Errorf("import chunk %s: read to end: %w", meta.ID, err)
	}

	if len(entries) != meta.Count {
		return nil, fmt.Errorf("import chunk %s: decoded %d entries, manifest says %d", meta.ID, len(entries), meta.Count)
	}
	if meta.SHA256 == "" {
		return nil, fmt.Errorf("import chunk %s: manifest has no sha256", meta.ID)
	}
	got := hex.EncodeToString(hasher.Sum(nil))
	if got != meta.SHA256 {
		return nil, fmt.Errorf("import chunk %s: sha256 mismatch: manifest says %s, chunk is %s", meta.ID, meta.SHA256, got)
	}
	return entries, nil
}

func (s *Store) importEntry(ctx context.Context, tx *sql.Tx, entry ExportEntry, delta *ImportResult) error {
	switch entry.Entity {
	case "observation":
		switch entry.Op {
		case "upsert":
			return s.importObservationUpsert(ctx, tx, entry, delta)
		case "delete":
			return s.importObservationDelete(ctx, tx, entry, delta)
		}
	case "prompt":
		switch entry.Op {
		case "upsert":
			return s.importPromptUpsert(ctx, tx, entry, delta)
		case "delete":
			return s.importPromptDelete(ctx, tx, entry, delta)
		}
	}
	return fmt.Errorf("unknown entity/op %q/%q at seq %d", entry.Entity, entry.Op, entry.Seq)
}

// importObservationUpsert applies one observation upsert by sync_id.
func (s *Store) importObservationUpsert(ctx context.Context, tx *sql.Tx, entry ExportEntry, delta *ImportResult) error {
	var p mutationObservation
	if err := json.Unmarshal(entry.Payload, &p); err != nil {
		return fmt.Errorf("decode observation payload at seq %d: %w", entry.Seq, err)
	}
	key := importEntityKey(entry, p.SyncID)
	if key == "" {
		return fmt.Errorf("observation at seq %d has no sync id", entry.Seq)
	}
	stamp := p.UpdatedAt
	if stamp == "" {
		stamp = p.CreatedAt
	}

	blocked, err := importTombstoneBlocks(ctx, tx, "observation", key, stamp)
	if err != nil {
		return err
	}
	if blocked {
		delta.Conflicts++
		return nil
	}

	var id int64
	var updatedAt, title, content string
	var pinned int
	var deletedAt sql.NullString
	err = tx.QueryRowContext(ctx,
		`SELECT id, updated_at, title, content, pinned, deleted_at
		 FROM observations WHERE sync_id = ?`, key,
	).Scan(&id, &updatedAt, &title, &content, &pinned, &deletedAt)

	switch {
	case errors.Is(err, sql.ErrNoRows):
		revisions := p.RevisionCount
		if revisions == 0 {
			revisions = 1
		}
		duplicates := p.DuplicateCount
		if duplicates == 0 {
			duplicates = 1
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO observations(session_id, type, title, content, project, scope, topic_key,
			     normalized_hash, revision_count, duplicate_count, last_seen_at, pinned, created_at,
			     updated_at, deleted_at, review_after, superseded_by, sync_id)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, COALESCE(NULLIF(?, ''), datetime('now')),
			     COALESCE(NULLIF(?, ''), datetime('now')), ?, ?, ?, ?)`,
			p.SessionID, p.Type, p.Title, p.Content, p.Project, p.Scope, p.TopicKey,
			p.NormalizedHash, revisions, duplicates, p.LastSeenAt, importBool(p.Pinned), p.CreatedAt,
			p.UpdatedAt, p.DeletedAt, p.ReviewAfter, p.SupersededBy, key,
		); err != nil {
			return fmt.Errorf("insert observation %s: %w", key, err)
		}
		delta.RowsUpserted++
		return nil
	case err != nil:
		return fmt.Errorf("lookup observation %s: %w", key, err)
	}

	same := p.Title == title && p.Content == content &&
		p.Pinned == (pinned != 0) && importNullStringEqual(p.DeletedAt, deletedAt)
	if same && p.UpdatedAt <= updatedAt {
		return nil
	}

	if p.UpdatedAt >= updatedAt {
		// Incoming wins: archive the local copy, then overwrite it.
		if err := importArchiveVersion(ctx, tx, id, title, content, updatedAt); err != nil {
			return fmt.Errorf("archive local observation %s: %w", key, err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE observations SET session_id = ?, type = ?, title = ?, content = ?, project = ?,
			     scope = ?, topic_key = ?, normalized_hash = ?, revision_count = ?, duplicate_count = ?,
			     last_seen_at = ?, pinned = ?, updated_at = ?, deleted_at = ?, review_after = ?,
			     superseded_by = ?
			 WHERE id = ?`,
			p.SessionID, p.Type, p.Title, p.Content, p.Project, p.Scope, p.TopicKey,
			p.NormalizedHash, p.RevisionCount, p.DuplicateCount, p.LastSeenAt, importBool(p.Pinned),
			p.UpdatedAt, p.DeletedAt, p.ReviewAfter, p.SupersededBy, id,
		); err != nil {
			return fmt.Errorf("update observation %s: %w", key, err)
		}
		delta.Conflicts++
		delta.RowsUpserted++
		return nil
	}

	// Local wins: keep the incoming copy as a version, change nothing.
	if err := importArchiveVersion(ctx, tx, id, p.Title, p.Content, stamp); err != nil {
		return fmt.Errorf("archive incoming observation %s: %w", key, err)
	}
	delta.Conflicts++
	return nil
}

// importObservationDelete applies one observation delete and records its
// tombstone. A delete older than the local row is a conflict and leaves the row.
func (s *Store) importObservationDelete(ctx context.Context, tx *sql.Tx, entry ExportEntry, delta *ImportResult) error {
	var p mutationObservation
	if len(entry.Payload) > 0 && string(entry.Payload) != "null" {
		if err := json.Unmarshal(entry.Payload, &p); err != nil {
			return fmt.Errorf("decode observation tombstone at seq %d: %w", entry.Seq, err)
		}
	}
	key := importEntityKey(entry, p.SyncID)
	if key == "" {
		return fmt.Errorf("observation tombstone at seq %d has no sync id", entry.Seq)
	}
	stamp := entry.OccurredAt
	if p.DeletedAt != nil {
		stamp = *p.DeletedAt
	} else if stamp == "" {
		stamp = p.UpdatedAt
	}

	var id int64
	var updatedAt string
	err := tx.QueryRowContext(ctx, `SELECT id, updated_at FROM observations WHERE sync_id = ?`, key).
		Scan(&id, &updatedAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// Nothing to remove; the tombstone still guards against stale upserts.
	case err != nil:
		return fmt.Errorf("lookup observation tombstone %s: %w", key, err)
	case updatedAt > stamp:
		delta.Conflicts++
	default:
		if p.DeletedAt != nil {
			if _, err := tx.ExecContext(ctx,
				`UPDATE observations SET deleted_at = ? WHERE id = ?`, *p.DeletedAt, id,
			); err != nil {
				return fmt.Errorf("soft delete observation %s: %w", key, err)
			}
		} else {
			if _, err := tx.ExecContext(ctx, `DELETE FROM observation_versions WHERE observation_id = ?`, id); err != nil {
				return fmt.Errorf("delete observation %s versions: %w", key, err)
			}
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM memory_relations WHERE source_id = ? OR target_id = ?`, id, id,
			); err != nil {
				return fmt.Errorf("delete observation %s relations: %w", key, err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM observations WHERE id = ?`, id); err != nil {
				return fmt.Errorf("delete observation %s: %w", key, err)
			}
		}
		delta.RowsDeleted++
	}
	return importRecordTombstone(ctx, tx, "observation", key, stamp)
}

// importPromptUpsert applies one prompt upsert by sync_id. Prompts are
// immutable, so a differing copy is resolved on created_at.
func (s *Store) importPromptUpsert(ctx context.Context, tx *sql.Tx, entry ExportEntry, delta *ImportResult) error {
	var p mutationPrompt
	if err := json.Unmarshal(entry.Payload, &p); err != nil {
		return fmt.Errorf("decode prompt payload at seq %d: %w", entry.Seq, err)
	}
	key := importEntityKey(entry, p.SyncID)
	if key == "" {
		return fmt.Errorf("prompt at seq %d has no sync id", entry.Seq)
	}
	stamp := importString(p.CreatedAt)

	blocked, err := importTombstoneBlocks(ctx, tx, "prompt", key, stamp)
	if err != nil {
		return err
	}
	if blocked {
		delta.Conflicts++
		return nil
	}

	var id int64
	var content, createdAt sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT id, content, created_at FROM user_prompts WHERE sync_id = ?`, key).
		Scan(&id, &content, &createdAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO user_prompts(session_id, content, project, created_at, sync_id)
			 VALUES(?, ?, ?, COALESCE(NULLIF(?, ''), datetime('now')), ?)`,
			p.SessionID, p.Content, p.Project, stamp, key,
		); err != nil {
			return fmt.Errorf("insert prompt %s: %w", key, err)
		}
		delta.RowsUpserted++
		return nil
	case err != nil:
		return fmt.Errorf("lookup prompt %s: %w", key, err)
	}

	if importNullStringEqual(p.Content, content) {
		return nil
	}
	delta.Conflicts++
	if stamp >= createdAt.String {
		if _, err := tx.ExecContext(ctx,
			`UPDATE user_prompts SET session_id = ?, content = ?, project = ?, created_at = ? WHERE id = ?`,
			p.SessionID, p.Content, p.Project, stamp, id,
		); err != nil {
			return fmt.Errorf("update prompt %s: %w", key, err)
		}
		delta.RowsUpserted++
	}
	return nil
}

// importPromptDelete removes a prompt by sync_id and records its tombstone.
func (s *Store) importPromptDelete(ctx context.Context, tx *sql.Tx, entry ExportEntry, delta *ImportResult) error {
	var p mutationPrompt
	if len(entry.Payload) > 0 && string(entry.Payload) != "null" {
		if err := json.Unmarshal(entry.Payload, &p); err != nil {
			return fmt.Errorf("decode prompt tombstone at seq %d: %w", entry.Seq, err)
		}
	}
	key := importEntityKey(entry, p.SyncID)
	if key == "" {
		return fmt.Errorf("prompt tombstone at seq %d has no sync id", entry.Seq)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM user_prompts WHERE sync_id = ?`, key)
	if err != nil {
		return fmt.Errorf("delete prompt %s: %w", key, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("delete prompt %s: %w", key, err)
	} else if n > 0 {
		delta.RowsDeleted += int(n)
	}
	stamp := entry.OccurredAt
	return importRecordTombstone(ctx, tx, "prompt", key, stamp)
}

// importArchiveVersion stores one losing copy of an observation with a version
// number that is unique for that observation. It is computed inside the
// transaction (MAX+1) rather than reused from a payload's revision_count, so
// repeated conflicts can never collide on (observation_id, version).
func importArchiveVersion(ctx context.Context, tx *sql.Tx, observationID int64, title, content, createdAt string) error {
	var version int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version), 0) + 1 FROM observation_versions WHERE observation_id = ?`,
		observationID,
	).Scan(&version); err != nil {
		return fmt.Errorf("next version for observation %d: %w", observationID, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO observation_versions(observation_id, title, content, version, created_at)
		 VALUES(?, ?, ?, ?, ?)`,
		observationID, title, content, version, createdAt,
	); err != nil {
		return fmt.Errorf("archive version %d of observation %d: %w", version, observationID, err)
	}
	return nil
}

// importEntityKey prefers the journal's entity key and falls back to the
// payload's sync id.
func importEntityKey(entry ExportEntry, payloadSyncID string) string {
	if entry.EntityKey != "" {
		return entry.EntityKey
	}
	return payloadSyncID
}

// importTombstoneBlocks reports whether a delete at or after at already exists
// for the entity, which means a stale upsert must not resurrect the row.
func importTombstoneBlocks(ctx context.Context, tx *sql.Tx, entity, key, at string) (bool, error) {
	if at == "" {
		return false, nil
	}
	var deletedAt string
	err := tx.QueryRowContext(ctx,
		`SELECT deleted_at FROM sync_delete_tombstones WHERE entity = ? AND entity_key = ?`, entity, key,
	).Scan(&deletedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lookup %s tombstone %s: %w", entity, key, err)
	}
	return deletedAt >= at, nil
}

// importRecordTombstone stores a delete marker, keeping the newest timestamp
// when the same entity was deleted more than once.
func importRecordTombstone(ctx context.Context, tx *sql.Tx, entity, key, at string) error {
	if at == "" {
		at = "1970-01-01 00:00:00"
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_delete_tombstones(entity, entity_key, deleted_at) VALUES(?, ?, ?)
		 ON CONFLICT(entity, entity_key) DO UPDATE SET deleted_at = excluded.deleted_at
		 WHERE excluded.deleted_at > sync_delete_tombstones.deleted_at`,
		entity, key, at,
	); err != nil {
		return fmt.Errorf("record %s tombstone %s: %w", entity, key, err)
	}
	return nil
}

// importNullStringEqual compares a payload pointer with a scanned NULL column.
func importNullStringEqual(p *string, v sql.NullString) bool {
	if p == nil {
		return !v.Valid
	}
	return v.Valid && *p == v.String
}

// importString dereferences an optional payload string.
func importString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// importBool encodes a payload bool as the schema's INTEGER.
func importBool(b bool) int {
	if b {
		return 1
	}
	return 0
}
