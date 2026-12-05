package store

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// exportReadManifest decodes the manifest written by Export.
func exportReadManifest(t *testing.T, dir string) Manifest {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	return m
}

// exportReadChunk gunzips a chunk and returns its non-empty JSONL lines.
func exportReadChunk(t *testing.T, dir, id string) [][]byte {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "chunks", id+".jsonl.gz"))
	if err != nil {
		t.Fatalf("open chunk %s: %v", id, err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip chunk %s: %v", id, err)
	}
	defer zr.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(zr); err != nil {
		t.Fatalf("read chunk %s: %v", id, err)
	}
	var lines [][]byte
	for _, line := range bytes.Split(buf.Bytes(), []byte("\n")) {
		if len(bytes.TrimSpace(line)) > 0 {
			lines = append(lines, line)
		}
	}
	return lines
}

// exportInsertMutations appends n journal rows directly, as a fixture for the
// chunking test. Their payloads are valid JSON like a real mutation's.
func exportInsertMutations(t *testing.T, s *Store, n int) {
	t.Helper()
	tx, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO sync_mutations(entity, entity_key, op, payload, occurred_at) VALUES('observation', ?, 'upsert', ?, datetime('now'))`)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	for i := 0; i < n; i++ {
		key := NewSyncID()
		if _, err := stmt.Exec(key, `{"sync_id":"`+key+`"}`); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestExportWritesManifestAndChunks(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"})
	m, err := s.Export(ctx, t.TempDir())
	if err != nil || len(m.Chunks) != 1 {
		t.Fatalf("%+v %v", m, err)
	}
}

// TestExportChunkIsContentAddressedGzippedJSONL checks the wire contract an
// import reads: the manifest names the chunk by the hash of its plain JSONL,
// and every line carries the journal entry with its row payload intact.
func TestExportChunkIsContentAddressedGzippedJSONL(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	pending, err := s.PendingMutations(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	m, err := s.Export(ctx, dir)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if m.Version != 1 {
		t.Fatalf("manifest version = %d, want 1", m.Version)
	}
	if len(m.Chunks) != 1 {
		t.Fatalf("got %d chunks, want 1", len(m.Chunks))
	}
	c := m.Chunks[0]
	if c.Count != len(pending) || c.FromSeq != pending[0].Seq || c.ToSeq != pending[len(pending)-1].Seq {
		t.Fatalf("chunk meta %+v does not describe %d mutations", c, len(pending))
	}

	lines := exportReadChunk(t, dir, c.ID)
	if len(lines) != c.Count {
		t.Fatalf("chunk has %d lines, manifest says %d", len(lines), c.Count)
	}

	plain := append(bytes.Join(lines, []byte("\n")), '\n')
	sum := sha256.Sum256(plain)
	if hex.EncodeToString(sum[:]) != c.SHA256 {
		t.Fatalf("sha256 = %q, manifest says %q", hex.EncodeToString(sum[:]), c.SHA256)
	}
	if c.ID != c.SHA256[:12] {
		t.Fatalf("id %q is not the first 12 hex of sha256 %q", c.ID, c.SHA256)
	}

	var line struct {
		Seq        int64           `json:"seq"`
		Entity     string          `json:"entity"`
		EntityKey  string          `json:"entity_key"`
		Op         string          `json:"op"`
		OccurredAt string          `json:"occurred_at"`
		Payload    json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(lines[0], &line); err != nil {
		t.Fatalf("line is not JSON: %v (%q)", err, lines[0])
	}
	if line.Seq != pending[0].Seq || line.Entity != "observation" || line.Op != "upsert" {
		t.Fatalf("line header = %+v, want seq %d observation upsert", line, pending[0].Seq)
	}
	if line.EntityKey == "" || line.OccurredAt == "" {
		t.Fatalf("line lost its identity: %+v", line)
	}
	var payload struct {
		SyncID string `json:"sync_id"`
		Title  string `json:"title"`
	}
	if err := json.Unmarshal(line.Payload, &payload); err != nil {
		t.Fatalf("payload is not JSON: %v (%q)", err, line.Payload)
	}
	if payload.SyncID != line.EntityKey {
		t.Fatalf("payload sync_id %q != entity key %q", payload.SyncID, line.EntityKey)
	}
	if payload.Title != "t" {
		t.Fatalf("payload title = %q, want t", payload.Title)
	}
}

// TestExportSplitsIntoChunksOfAtMost500 covers the chunk boundary: 501 pending
// mutations become a full 500-mutation chunk and a 1-mutation chunk.
func TestExportSplitsIntoChunksOfAtMost500(t *testing.T) {
	s := openTestStore(t)
	exportInsertMutations(t, s, 501)

	dir := t.TempDir()
	m, err := s.Export(context.Background(), dir)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if len(m.Chunks) != 2 {
		t.Fatalf("got %d chunks, want 2: %+v", len(m.Chunks), m.Chunks)
	}
	if m.Chunks[0].Count != 500 || m.Chunks[0].FromSeq != 1 || m.Chunks[0].ToSeq != 500 {
		t.Fatalf("first chunk = %+v, want 500 mutations seq 1..500", m.Chunks[0])
	}
	if m.Chunks[1].Count != 1 || m.Chunks[1].FromSeq != 501 || m.Chunks[1].ToSeq != 501 {
		t.Fatalf("second chunk = %+v, want 1 mutation seq 501..501", m.Chunks[1])
	}
	for _, c := range m.Chunks {
		if got := len(exportReadChunk(t, dir, c.ID)); got != c.Count {
			t.Fatalf("chunk %s has %d lines, manifest says %d", c.ID, got, c.Count)
		}
	}
}

// TestExportEmptyWritesEmptyManifest checks that nothing pending still yields a
// valid manifest with an empty array (not null) and no chunk files.
func TestExportEmptyWritesEmptyManifest(t *testing.T) {
	s := openTestStore(t)
	dir := t.TempDir()
	m, err := s.Export(context.Background(), dir)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if m.Version != 1 || len(m.Chunks) != 0 {
		t.Fatalf("manifest = %+v, want version 1 with no chunks", m)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"chunks":[]`) {
		t.Fatalf("empty chunks did not encode as []: %s", raw)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "chunks"))
	if err != nil {
		t.Fatalf("read chunks dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("got %d chunk files for an empty export", len(entries))
	}
}

// TestExportPrunesAckedChunks checks that a re-export after the journal is
// acknowledged leaves neither stale chunk files nor stale manifest entries:
// the manifest is the index and the directory follows it.
func TestExportPrunesAckedChunks(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	first, err := s.Export(ctx, dir)
	if err != nil {
		t.Fatalf("first Export: %v", err)
	}
	if len(first.Chunks) != 1 {
		t.Fatalf("first export has %d chunks, want 1", len(first.Chunks))
	}

	ms, err := s.PendingMutations(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	seqs := make([]int64, len(ms))
	for i, m := range ms {
		seqs[i] = m.Seq
	}
	if err := s.AckMutations(ctx, seqs); err != nil {
		t.Fatal(err)
	}

	second, err := s.Export(ctx, dir)
	if err != nil {
		t.Fatalf("second Export: %v", err)
	}
	if len(second.Chunks) != 0 {
		t.Fatalf("second export has %d chunks, want 0", len(second.Chunks))
	}
	entries, err := os.ReadDir(filepath.Join(dir, "chunks"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("acked chunks were not pruned: %v", entries)
	}
}

// TestExportPruneLeavesUnrelatedFiles checks the prune only removes
// chunks/*.jsonl.gz: anything else in the export directory survives.
func TestExportPruneLeavesUnrelatedFiles(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SavePrompt(ctx, "manual-save-x", "x", "a prompt"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := s.Export(ctx, dir); err != nil {
		t.Fatalf("first Export: %v", err)
	}

	notes := filepath.Join(dir, "notes.txt")
	keep := filepath.Join(dir, "chunks", "keep.txt")
	for _, path := range []string{notes, keep} {
		if err := os.WriteFile(path, []byte("keep me"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ms, err := s.PendingMutations(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	seqs := make([]int64, len(ms))
	for i, m := range ms {
		seqs[i] = m.Seq
	}
	if err := s.AckMutations(ctx, seqs); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Export(ctx, dir); err != nil {
		t.Fatalf("second Export: %v", err)
	}

	for _, path := range []string{notes, keep} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("unrelated file %s was removed: %v", path, err)
		}
	}
}

// TestExportLeavesNoTemporaryFiles checks the atomic writes cleaned up after
// themselves: the directory holds exactly the manifest and its chunks.
func TestExportLeavesNoTemporaryFiles(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SavePrompt(ctx, "manual-save-x", "x", "a prompt"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	m, err := s.Export(ctx, dir)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	want := map[string]bool{"manifest.json": true}
	for _, c := range m.Chunks {
		want[filepath.Join("chunks", c.ID+".jsonl.gz")] = true
	}
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if !want[rel] {
			t.Errorf("unexpected file %s", rel)
		}
		delete(want, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for missing := range want {
		t.Errorf("missing file %s", missing)
	}
}
