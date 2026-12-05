package store

import (
	"context"
	"os"
	"path/filepath"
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
