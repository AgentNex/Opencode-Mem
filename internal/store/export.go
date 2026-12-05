package store

// Chunked export: the git-friendly half of sync. Export snapshots the pending
// mutations of the local journal into content-addressed gzipped JSONL chunks
// plus a manifest. Import (import.go) replays them; because a chunk's id is the
// hash of its content, re-exporting unchanged data rewrites identical files and
// a git-synced export directory only ever sees new files as diffs.
//
// The manifest is the sole index of an export directory: readers must list
// chunks through it, never by globbing chunks/. Export prunes chunk files the
// new manifest does not reference, so an acked-and-re-exported journal leaves
// no stale chunks behind; a git-synced directory keeps the removed ones in its
// history.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ExportChunkSize is the maximum number of mutations in one chunk.
const ExportChunkSize = 500

// manifestVersion is the on-disk format version of Manifest.
const manifestVersion = 1

// Export directory layout. Import (import.go) reads chunks only through the
// manifest, never by listing the directory.
const (
	manifestFileName = "manifest.json"
	chunksDirName    = "chunks"
)

// chunkPath is where a chunk with the given id lives inside an export dir.
func chunkPath(dir, id string) string {
	return filepath.Join(dir, chunksDirName, id+".jsonl.gz")
}

// readManifest loads the manifest that indexes an export directory.
func readManifest(dir string) (Manifest, error) {
	var m Manifest
	data, err := os.ReadFile(filepath.Join(dir, manifestFileName))
	if err != nil {
		return m, fmt.Errorf("read export manifest: %w", err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("decode export manifest: %w", err)
	}
	return m, nil
}

// Manifest describes an export directory: the format version and one entry
// per chunk file, in journal order.
type Manifest struct {
	Version int         `json:"version"`
	Chunks  []ChunkMeta `json:"chunks"`
}

// ChunkMeta identifies one chunk file and the journal range it covers.
type ChunkMeta struct {
	ID      string `json:"id"`
	SHA256  string `json:"sha256"`
	Count   int    `json:"count"`
	FromSeq int64  `json:"from_seq"`
	ToSeq   int64  `json:"to_seq"`
}

// ExportEntry is one JSONL line of a chunk: a journal mutation with its row
// payload embedded as JSON. EntityKey is the row's sync_id, so import can
// upsert by identity without opening the payload first.
type ExportEntry struct {
	Seq        int64           `json:"seq"`
	Entity     string          `json:"entity"`
	EntityKey  string          `json:"entity_key"`
	Op         string          `json:"op"`
	OccurredAt string          `json:"occurred_at"`
	Payload    json.RawMessage `json:"payload"`
}

// Export writes every pending mutation to dir, grouped into chunks of at most
// ExportChunkSize, and returns the manifest it wrote. Both chunk files and the
// manifest are written atomically (temp file + rename). Export does not
// acknowledge anything: the journal only advances once a remote has the data.
func (s *Store) Export(ctx context.Context, dir string) (Manifest, error) {
	manifest := Manifest{Version: manifestVersion, Chunks: []ChunkMeta{}}

	pending, err := s.PendingMutations(ctx, 0)
	if err != nil {
		return manifest, err
	}
	if err := os.MkdirAll(filepath.Join(dir, chunksDirName), 0o755); err != nil {
		return manifest, fmt.Errorf("create export directory: %w", err)
	}

	for start := 0; start < len(pending); start += ExportChunkSize {
		end := min(start+ExportChunkSize, len(pending))
		meta, err := s.exportChunk(dir, pending[start:end])
		if err != nil {
			return manifest, err
		}
		manifest.Chunks = append(manifest.Chunks, meta)
	}

	data, err := json.Marshal(manifest)
	if err != nil {
		return manifest, fmt.Errorf("encode export manifest: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dir, manifestFileName), data); err != nil {
		return manifest, err
	}
	// The manifest is now the index of record: drop chunk files it no longer
	// names, after the new one is safely in place.
	if err := pruneExportChunks(dir, manifest); err != nil {
		return manifest, err
	}
	return manifest, nil
}

// pruneExportChunks removes chunks/*.jsonl.gz files that the manifest does not
// reference. It only touches that one glob inside dir/chunks; anything else in
// the export directory is left alone.
func pruneExportChunks(dir string, manifest Manifest) error {
	keep := make(map[string]bool, len(manifest.Chunks))
	for _, c := range manifest.Chunks {
		keep[c.ID+".jsonl.gz"] = true
	}
	entries, err := os.ReadDir(filepath.Join(dir, chunksDirName))
	if err != nil {
		return fmt.Errorf("prune export chunks: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".jsonl.gz") || keep[name] {
			continue
		}
		if err := os.Remove(filepath.Join(dir, chunksDirName, name)); err != nil {
			return fmt.Errorf("prune export chunk %s: %w", name, err)
		}
	}
	return nil
}

// exportChunk encodes one group of mutations as gzipped JSONL, writes it to
// chunks/<id>.jsonl.gz and returns its manifest entry.
func (s *Store) exportChunk(dir string, mutations []Mutation) (ChunkMeta, error) {
	var plain bytes.Buffer
	for _, m := range mutations {
		entry := ExportEntry{
			Seq:        m.Seq,
			Entity:     m.Entity,
			EntityKey:  m.EntityKey,
			Op:         m.Op,
			OccurredAt: m.OccurredAt,
			Payload:    json.RawMessage(m.Payload),
		}
		if len(m.Payload) == 0 {
			entry.Payload = json.RawMessage("null")
		}
		line, err := json.Marshal(entry)
		if err != nil {
			return ChunkMeta{}, fmt.Errorf("encode export entry seq %d: %w", m.Seq, err)
		}
		plain.Write(line)
		plain.WriteByte('\n')
	}

	sum := sha256.Sum256(plain.Bytes())
	sha := hex.EncodeToString(sum[:])
	meta := ChunkMeta{
		ID:      sha[:12],
		SHA256:  sha,
		Count:   len(mutations),
		FromSeq: mutations[0].Seq,
		ToSeq:   mutations[len(mutations)-1].Seq,
	}

	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	if _, err := zw.Write(plain.Bytes()); err != nil {
		return ChunkMeta{}, fmt.Errorf("compress export chunk %s: %w", meta.ID, err)
	}
	if err := zw.Close(); err != nil {
		return ChunkMeta{}, fmt.Errorf("compress export chunk %s: %w", meta.ID, err)
	}

	path := chunkPath(dir, meta.ID)
	if err := writeFileAtomic(path, compressed.Bytes()); err != nil {
		return ChunkMeta{}, err
	}
	return meta, nil
}

// ReadExportChunk decodes one chunk of an export directory and verifies it
// against its manifest entry. A push uses it to upload exactly what Export
// wrote without duplicating the on-disk format.
func ReadExportChunk(dir string, meta ChunkMeta) ([]ExportEntry, error) {
	if err := importValidateChunkID(meta.ID); err != nil {
		return nil, err
	}
	return importReadChunk(dir, meta)
}

// writeFileAtomic writes data to path through a temporary file in the same
// directory, then renames it into place, so a reader never sees a partial file.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once the rename succeeds

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	// CreateTemp makes 0600 files; exports are meant to be read by git and
	// other tools, so match the database's ordinary permissions.
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename into %s: %w", path, err)
	}
	return nil
}
