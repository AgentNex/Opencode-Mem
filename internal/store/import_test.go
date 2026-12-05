package store

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// importSaveObservation stores one observation and returns its result.
func importSaveObservation(t *testing.T, s *Store, title string) SaveResult {
	t.Helper()
	res, err := s.SaveObservation(context.Background(), SaveInput{
		SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: title, Content: "c", Scope: "project",
	})
	if err != nil {
		t.Fatalf("SaveObservation: %v", err)
	}
	return res
}

// importExport exports s into dir and returns the manifest.
func importExport(t *testing.T, s *Store, dir string) Manifest {
	t.Helper()
	m, err := s.Export(context.Background(), dir)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	return m
}

// importCount runs a scalar count query.
func importCount(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

// TestImportIsIdempotent is the task's contract test: a chunk applies once and
// is skipped the second time, so importing the same directory is a no-op.
func TestImportIsIdempotent(t *testing.T) {
	src, dst := openTestStore(t), openTestStore(t)
	ctx := context.Background()
	importSaveObservation(t, src, "t")
	dir := t.TempDir()
	importExport(t, src, dir)

	a, err := dst.Import(ctx, dir)
	if err != nil {
		t.Fatalf("first Import: %v", err)
	}
	b, err := dst.Import(ctx, dir)
	if err != nil {
		t.Fatalf("second Import: %v", err)
	}
	if a.RowsUpserted != 1 || b.RowsUpserted != 0 || b.ChunksSkipped != 1 {
		t.Fatalf("%+v %+v", a, b)
	}
	if a.ChunksApplied != 1 || b.ChunksApplied != 0 {
		t.Fatalf("chunk counters: %+v %+v", a, b)
	}
}

// TestImportAppliesSoftDeleteTombstone checks a soft delete travels as a
// tombstone and leaves the row marked deleted, not absent.
func TestImportAppliesSoftDeleteTombstone(t *testing.T) {
	src, dst := openTestStore(t), openTestStore(t)
	ctx := context.Background()
	res := importSaveObservation(t, src, "t")
	if err := src.DeleteObservation(ctx, res.ID, false); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	importExport(t, src, dir)

	r, err := dst.Import(ctx, dir)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if r.RowsUpserted != 1 || r.RowsDeleted != 1 {
		t.Fatalf("result = %+v, want 1 upserted and 1 deleted", r)
	}
	if n := importCount(t, dst, `SELECT count(*) FROM observations WHERE deleted_at IS NOT NULL`); n != 1 {
		t.Fatalf("got %d soft-deleted rows, want 1", n)
	}
	if n := importCount(t, dst, `SELECT count(*) FROM sync_delete_tombstones WHERE entity = 'observation'`); n != 1 {
		t.Fatalf("got %d tombstones, want 1", n)
	}
}

// TestImportAppliesHardDeleteTombstone checks a hard delete removes the row a
// previous chunk created and records the tombstone.
func TestImportAppliesHardDeleteTombstone(t *testing.T) {
	src, dst := openTestStore(t), openTestStore(t)
	ctx := context.Background()
	res := importSaveObservation(t, src, "t")
	dir := t.TempDir()
	importExport(t, src, dir)
	if _, err := dst.Import(ctx, dir); err != nil {
		t.Fatalf("first Import: %v", err)
	}

	if err := src.DeleteObservation(ctx, res.ID, true); err != nil {
		t.Fatal(err)
	}
	importExport(t, src, dir)
	r, err := dst.Import(ctx, dir)
	if err != nil {
		t.Fatalf("second Import: %v", err)
	}
	if r.RowsDeleted != 1 {
		t.Fatalf("RowsDeleted = %d, want 1 (%+v)", r.RowsDeleted, r)
	}
	if n := importCount(t, dst, `SELECT count(*) FROM observations`); n != 0 {
		t.Fatalf("got %d rows after a hard delete, want 0", n)
	}
	if n := importCount(t, dst, `SELECT count(*) FROM sync_delete_tombstones WHERE entity = 'observation'`); n != 1 {
		t.Fatalf("got %d tombstones, want 1", n)
	}
}

// TestImportConflictKeepsLoserAsVersion drives the same sync_id through two
// stores with different updated_at values: the newer row wins and the loser is
// archived in observation_versions.
func TestImportConflictKeepsLoserAsVersion(t *testing.T) {
	src, dst := openTestStore(t), openTestStore(t)
	ctx := context.Background()
	res := importSaveObservation(t, src, "t")
	dir := t.TempDir()
	importExport(t, src, dir)
	if _, err := dst.Import(ctx, dir); err != nil {
		t.Fatalf("first Import: %v", err)
	}

	// Ack the first mutation so the next export carries only the update.
	ms, err := src.PendingMutations(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	seqs := make([]int64, len(ms))
	for i, m := range ms {
		seqs[i] = m.Seq
	}
	if err := src.AckMutations(ctx, seqs); err != nil {
		t.Fatal(err)
	}
	if _, err := src.UpdateObservation(ctx, res.ID, "new title", "new content"); err != nil {
		t.Fatal(err)
	}
	// Make the destination's copy unambiguously older than the incoming one.
	if _, err := dst.DB.Exec(`UPDATE observations SET updated_at = '2000-01-01 00:00:00'`); err != nil {
		t.Fatal(err)
	}
	importExport(t, src, dir)

	r, err := dst.Import(ctx, dir)
	if err != nil {
		t.Fatalf("second Import: %v", err)
	}
	if r.Conflicts != 1 || r.RowsUpserted != 1 {
		t.Fatalf("result = %+v, want 1 conflict and 1 upserted row", r)
	}
	var title string
	if err := dst.DB.QueryRow(`SELECT title FROM observations LIMIT 1`).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "new title" {
		t.Fatalf("title = %q, want the newer %q", title, "new title")
	}
	if n := importCount(t, dst, `SELECT count(*) FROM observation_versions WHERE title = 't' AND content = 'c'`); n != 1 {
		t.Fatalf("loser was not kept as one version (got %d)", n)
	}
}

// TestImportIgnoresChunksOutsideManifest guards the "manifest is the sole
// index" rule: an extra chunk file in chunks/ must never be read.
func TestImportIgnoresChunksOutsideManifest(t *testing.T) {
	src, dst := openTestStore(t), openTestStore(t)
	other := openTestStore(t)
	ctx := context.Background()
	importSaveObservation(t, src, "from manifest")
	importSaveObservation(t, other, "not in manifest")

	dir := t.TempDir()
	importExport(t, src, dir)
	otherDir := t.TempDir()
	otherManifest := importExport(t, other, otherDir)
	data, err := os.ReadFile(filepath.Join(otherDir, "chunks", otherManifest.Chunks[0].ID+".jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "chunks", "unreferenced.jsonl.gz"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	r, err := dst.Import(ctx, dir)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if r.RowsUpserted != 1 {
		t.Fatalf("RowsUpserted = %d, want 1", r.RowsUpserted)
	}
	if n := importCount(t, dst, `SELECT count(*) FROM observations`); n != 1 {
		t.Fatalf("got %d rows, want only the manifest's 1", n)
	}
}

// TestImportRecordsSourceSequences checks the chunk's journal range is stored
// with the applied chunk, which is how a later pull resumes.
func TestImportRecordsSourceSequences(t *testing.T) {
	src, dst := openTestStore(t), openTestStore(t)
	ctx := context.Background()
	importSaveObservation(t, src, "t")
	dir := t.TempDir()
	m := importExport(t, src, dir)
	if _, err := dst.Import(ctx, dir); err != nil {
		t.Fatalf("Import: %v", err)
	}

	var from, to, count int
	if err := dst.DB.QueryRow(`SELECT from_seq, to_seq, count FROM sync_chunks WHERE id = ?`, m.Chunks[0].ID).
		Scan(&from, &to, &count); err != nil {
		t.Fatal(err)
	}
	if int64(from) != m.Chunks[0].FromSeq || int64(to) != m.Chunks[0].ToSeq || count != m.Chunks[0].Count {
		t.Fatalf("sync_chunks = %d..%d (%d), manifest says %+v", from, to, count, m.Chunks[0])
	}
}

// TestImportRoundTripsPrompts covers the other journaled entity.
func TestImportRoundTripsPrompts(t *testing.T) {
	src, dst := openTestStore(t), openTestStore(t)
	ctx := context.Background()
	if _, err := src.SavePrompt(ctx, "manual-save-x", "x", "a prompt"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	importExport(t, src, dir)

	r, err := dst.Import(ctx, dir)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if r.RowsUpserted != 1 {
		t.Fatalf("RowsUpserted = %d, want 1", r.RowsUpserted)
	}
	if n := importCount(t, dst, `SELECT count(*) FROM user_prompts WHERE content = 'a prompt'`); n != 1 {
		t.Fatalf("got %d prompts, want 1", n)
	}
}

// TestImportRejectsNewerManifestVersion refuses an export from a newer format
// instead of guessing at it.
func TestImportRejectsNewerManifestVersion(t *testing.T) {
	dst := openTestStore(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "chunks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"version":2,"chunks":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Import(context.Background(), dir); err == nil {
		t.Fatal("expected Import to refuse a newer manifest version")
	}
}

// importWriteChunk writes one gzipped JSONL chunk plus its manifest metadata
// into dir, computing the sha256 exactly as Export does.
func importWriteChunk(t *testing.T, dir string, entries []ExportEntry) ChunkMeta {
	t.Helper()
	var plain bytes.Buffer
	for _, e := range entries {
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		plain.Write(line)
		plain.WriteByte('\n')
	}
	sum := sha256.Sum256(plain.Bytes())
	sha := hex.EncodeToString(sum[:])
	meta := ChunkMeta{ID: sha[:12], SHA256: sha, Count: len(entries), FromSeq: entries[0].Seq, ToSeq: entries[len(entries)-1].Seq}

	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	if _, err := zw.Write(plain.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "chunks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "chunks", meta.ID+".jsonl.gz"), compressed.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return meta
}

// importWriteManifest writes a v1 manifest naming chunks.
func importWriteManifest(t *testing.T, dir string, chunks ...ChunkMeta) {
	t.Helper()
	data, err := json.Marshal(Manifest{Version: 1, Chunks: chunks})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// importObservationEntry builds an observation upsert entry by hand, so a test
// controls updated_at and revision_count independently of the save paths.
func importObservationEntry(seq int64, syncID, title, updatedAt string, revision int) ExportEntry {
	payload, err := json.Marshal(mutationObservation{
		SyncID: syncID, SessionID: "manual-save-x", Type: "bugfix", Title: title, Content: "c",
		Scope: "project", RevisionCount: revision, DuplicateCount: 1,
		CreatedAt: "2026-01-01 00:00:00", UpdatedAt: updatedAt,
	})
	if err != nil {
		panic(err)
	}
	return ExportEntry{Seq: seq, Entity: "observation", EntityKey: syncID, Op: "upsert", OccurredAt: updatedAt, Payload: payload}
}

// TestImportRejectsPathTraversalChunkID guards the manifest as untrusted
// input: an id that escapes the export directory is refused before any file is
// opened, even when a valid chunk sits at the traversal target.
func TestImportRejectsPathTraversalChunkID(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "export")
	if err := os.MkdirAll(filepath.Join(dir, "chunks"), 0o755); err != nil {
		t.Fatal(err)
	}

	// A valid chunk at base/escape.jsonl.gz, which ../../escape would reach.
	plant := t.TempDir()
	meta := importWriteChunk(t, plant, []ExportEntry{importObservationEntry(1, NewSyncID(), "escaped", "2026-01-01 00:00:00", 1)})
	data, err := os.ReadFile(filepath.Join(plant, "chunks", meta.ID+".jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "escape.jsonl.gz"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	importWriteManifest(t, dir, ChunkMeta{ID: "../../escape", SHA256: meta.SHA256, Count: 1})
	dst := openTestStore(t)
	_, err = dst.Import(context.Background(), dir)
	if err == nil {
		t.Fatal("expected Import to reject a path-traversal chunk id")
	}
	if !strings.Contains(err.Error(), "invalid chunk id") {
		t.Fatalf("error does not name the invalid id: %v", err)
	}
	if n := importCount(t, dst, `SELECT count(*) FROM observations`); n != 0 {
		t.Fatalf("traversal chunk was applied: %d rows", n)
	}
}

// TestImportRepeatedConflictsGetDistinctVersions imports three chunks for one
// observation where every payload claims revision_count 1. With version numbers
// taken from the payload the second conflict would reuse version 1; MAX+1 keeps
// them distinct.
func TestImportRepeatedConflictsGetDistinctVersions(t *testing.T) {
	dst := openTestStore(t)
	dir := t.TempDir()
	key := NewSyncID()
	chunks := []ChunkMeta{
		importWriteChunk(t, dir, []ExportEntry{importObservationEntry(1, key, "one", "2026-01-01 00:00:00", 1)}),
		importWriteChunk(t, dir, []ExportEntry{importObservationEntry(2, key, "two", "2026-02-01 00:00:00", 1)}),
		importWriteChunk(t, dir, []ExportEntry{importObservationEntry(3, key, "three", "2026-03-01 00:00:00", 1)}),
	}
	importWriteManifest(t, dir, chunks...)

	if _, err := dst.Import(context.Background(), dir); err != nil {
		t.Fatalf("Import: %v", err)
	}
	var title string
	if err := dst.DB.QueryRow(`SELECT title FROM observations LIMIT 1`).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "three" {
		t.Fatalf("title = %q, want the newest %q", title, "three")
	}
	if n := importCount(t, dst, `SELECT count(*) FROM observation_versions`); n != 2 {
		t.Fatalf("got %d archived versions, want 2", n)
	}
	if n := importCount(t, dst, `SELECT count(DISTINCT version) FROM observation_versions`); n != 2 {
		t.Fatalf("archived versions are not distinct: %d distinct of 2", n)
	}
}

// TestImportRejectsCorruptedChunk flips a byte inside a chunk while keeping it
// valid gzip and JSON, so only the manifest sha256 can catch it. The chunk is
// rejected and nothing is applied.
func TestImportRejectsCorruptedChunk(t *testing.T) {
	src, dst := openTestStore(t), openTestStore(t)
	ctx := context.Background()
	importSaveObservation(t, src, "t")
	dir := t.TempDir()
	m := importExport(t, src, dir)
	path := filepath.Join(dir, "chunks", m.Chunks[0].ID+".jsonl.gz")

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	corrupted := bytes.Replace(plain, []byte(`"c"`), []byte(`"d"`), 1)
	if bytes.Equal(corrupted, plain) {
		t.Fatal("nothing was corrupted")
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(corrupted); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = dst.Import(ctx, dir)
	if err == nil {
		t.Fatal("expected Import to reject a corrupted chunk")
	}
	if !strings.Contains(err.Error(), m.Chunks[0].ID) {
		t.Fatalf("error does not name chunk %s: %v", m.Chunks[0].ID, err)
	}
	if !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("error is not a sha256 mismatch: %v", err)
	}
	if n := importCount(t, dst, `SELECT count(*) FROM observations`); n != 0 {
		t.Fatalf("corrupted chunk applied %d rows", n)
	}
	if n := importCount(t, dst, `SELECT count(*) FROM sync_chunks`); n != 0 {
		t.Fatalf("corrupted chunk was recorded: %d", n)
	}
}
