// Package sync replicates a store's journal to and from a remote: Push sends
// local mutations, Pull replays remote ones, and Auto keeps both happening in
// the background with a debounce and exponential backoff.
//
// Local SQLite stays the source of truth. A remote is a durable relay, and
// every chunk is content-addressed and idempotent, so a retry after a lost
// response never duplicates data.
package sync

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gentleman-programming/opencode-mem/internal/cloud"
	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// SyncStatus is the replication state of one remote.
type SyncStatus = store.SyncStatus

// Backoff bounds for a failing remote, and the autosync cadence.
const (
	// MinBackoff is the first retry delay after a failure.
	MinBackoff = 30 * time.Second
	// MaxBackoff caps the exponential retry delay.
	MaxBackoff = 30 * time.Minute
	// defaultTick is how often autosync tries a healthy remote.
	defaultTick = 30 * time.Second
	// defaultDebounce is how long autosync waits for local writes to settle.
	defaultDebounce = 2 * time.Second
	// pushBatchChunks bounds how many chunks one push request carries.
	pushBatchChunks = 16
	// pullPageLimit is the page size asked of a remote.
	pullPageLimit = 500
	// httpTimeout bounds one sync request.
	httpTimeout = 30 * time.Second
	// maxResponseBytes bounds how much of a response is read.
	maxResponseBytes = 8 << 20
	// pullManifestVersion is the export format version Pull synthesizes.
	pullManifestVersion = 1
)

// Export directory layout, mirrored from internal/store.
const (
	pullManifestFile = "manifest.json"
	pullChunksDir    = "chunks"
)

// httpClient is shared so connections are reused across a sync run.
var httpClient = &http.Client{Timeout: httpTimeout}

// remoteKey is the name a remote's state is stored under.
func remoteKey(r cloud.Remote) string {
	if r.Name != "" {
		return r.Name
	}
	return r.URL
}

// Push exports the pending journal, uploads each chunk, and acknowledges the
// mutations only once the remote has answered 2xx. Chunks the remote already
// holds are acknowledged too: they are present, not lost.
func Push(ctx context.Context, st *store.Store, r cloud.Remote) error {
	if err := push(ctx, st, r); err != nil {
		recordFailure(ctx, st, r, err)
		return err
	}
	return st.RecordSyncSuccess(ctx, remoteKey(r))
}

// push is Push without the status bookkeeping.
func push(ctx context.Context, st *store.Store, r cloud.Remote) error {
	dir, err := os.MkdirTemp("", "opencode-mem-push-*")
	if err != nil {
		return fmt.Errorf("push: create temp dir: %w", err)
	}
	defer os.RemoveAll(dir)

	manifest, err := st.Export(ctx, dir)
	if err != nil {
		return fmt.Errorf("push: export: %w", err)
	}

	for start := 0; start < len(manifest.Chunks); start += pushBatchChunks {
		end := min(start+pushBatchChunks, len(manifest.Chunks))
		chunks := make([]cloud.Chunk, 0, end-start)
		seqs := make(map[string][]int64, end-start)
		for _, meta := range manifest.Chunks[start:end] {
			entries, err := store.ReadExportChunk(dir, meta)
			if err != nil {
				return fmt.Errorf("push: %w", err)
			}
			chunk := cloud.Chunk{ID: meta.ID, Mutations: make([]cloud.ChunkMutation, 0, len(entries))}
			ids := make([]int64, 0, len(entries))
			for _, e := range entries {
				chunk.Mutations = append(chunk.Mutations, cloud.ChunkMutation{
					Entity:     e.Entity,
					EntityKey:  e.EntityKey,
					Op:         e.Op,
					Payload:    string(e.Payload),
					OccurredAt: e.OccurredAt,
				})
				ids = append(ids, e.Seq)
			}
			chunks = append(chunks, chunk)
			seqs[meta.ID] = ids
		}

		resp, err := postPush(ctx, r, chunks)
		if err != nil {
			return err
		}
		acked := make([]int64, 0)
		for _, id := range append(append([]string{}, resp.Accepted...), resp.Present...) {
			acked = append(acked, seqs[id]...)
		}
		if err := st.AckMutations(ctx, acked); err != nil {
			return fmt.Errorf("push: ack: %w", err)
		}
	}
	return nil
}

// Pull reads the remote journal since the last pulled cursor, imports it
// through a temporary export directory, and advances the cursor only after the
// import succeeded.
func Pull(ctx context.Context, st *store.Store, r cloud.Remote) error {
	if err := pull(ctx, st, r); err != nil {
		recordFailure(ctx, st, r, err)
		return err
	}
	return st.RecordSyncSuccess(ctx, remoteKey(r))
}

// pull is Pull without the status bookkeeping.
func pull(ctx context.Context, st *store.Store, r cloud.Remote) error {
	key := remoteKey(r)
	cursor, err := st.PullCursor(ctx, key)
	if err != nil {
		return err
	}

	for {
		page, err := getPull(ctx, r, cursor, pullPageLimit)
		if err != nil {
			return err
		}
		if len(page.Mutations) > 0 {
			if err := importPullPage(ctx, st, page.Mutations); err != nil {
				return err
			}
		}
		if page.NextCursor > cursor {
			cursor = page.NextCursor
			if err := st.SetPullCursor(ctx, key, cursor); err != nil {
				return err
			}
		}
		if !page.HasMore || len(page.Mutations) == 0 {
			return nil
		}
	}
}

// importPullPage writes pulled mutations as a valid export directory and
// replays it with store.Import, so pull shares import's conflict handling and
// idempotence instead of reimplementing them.
func importPullPage(ctx context.Context, st *store.Store, mutations []cloud.ChunkMutation) error {
	dir, err := os.MkdirTemp("", "opencode-mem-pull-*")
	if err != nil {
		return fmt.Errorf("pull: create temp dir: %w", err)
	}
	defer os.RemoveAll(dir)
	if err := os.MkdirAll(filepath.Join(dir, pullChunksDir), 0o755); err != nil {
		return fmt.Errorf("pull: create chunks dir: %w", err)
	}

	manifest := store.Manifest{Version: pullManifestVersion, Chunks: []store.ChunkMeta{}}
	for start := 0; start < len(mutations); start += store.ExportChunkSize {
		end := min(start+store.ExportChunkSize, len(mutations))
		meta, err := writePullChunk(dir, mutations[start:end])
		if err != nil {
			return err
		}
		manifest.Chunks = append(manifest.Chunks, meta)
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("pull: encode manifest: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, pullManifestFile), data, 0o644); err != nil {
		return fmt.Errorf("pull: write manifest: %w", err)
	}

	if _, err := st.Import(ctx, dir); err != nil {
		return fmt.Errorf("pull: import: %w", err)
	}
	return nil
}

// writePullChunk encodes mutations exactly as store.Export would: gzipped
// JSONL named by a sha256 prefix, with the manifest entry that indexes it.
func writePullChunk(dir string, mutations []cloud.ChunkMutation) (store.ChunkMeta, error) {
	var plain bytes.Buffer
	for _, m := range mutations {
		payload := json.RawMessage(m.Payload)
		if len(payload) == 0 {
			payload = json.RawMessage("null")
		}
		line, err := json.Marshal(store.ExportEntry{
			Seq:        m.Seq,
			Entity:     m.Entity,
			EntityKey:  m.EntityKey,
			Op:         m.Op,
			OccurredAt: m.OccurredAt,
			Payload:    payload,
		})
		if err != nil {
			return store.ChunkMeta{}, fmt.Errorf("pull: encode entry seq %d: %w", m.Seq, err)
		}
		plain.Write(line)
		plain.WriteByte('\n')
	}

	sum := sha256.Sum256(plain.Bytes())
	sha := hex.EncodeToString(sum[:])
	meta := store.ChunkMeta{
		ID:      sha[:12],
		SHA256:  sha,
		Count:   len(mutations),
		FromSeq: mutations[0].Seq,
		ToSeq:   mutations[len(mutations)-1].Seq,
	}

	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	if _, err := zw.Write(plain.Bytes()); err != nil {
		return store.ChunkMeta{}, fmt.Errorf("pull: compress chunk %s: %w", meta.ID, err)
	}
	if err := zw.Close(); err != nil {
		return store.ChunkMeta{}, fmt.Errorf("pull: compress chunk %s: %w", meta.ID, err)
	}
	path := filepath.Join(dir, pullChunksDir, meta.ID+".jsonl.gz")
	if err := os.WriteFile(path, compressed.Bytes(), 0o644); err != nil {
		return store.ChunkMeta{}, fmt.Errorf("pull: write chunk %s: %w", meta.ID, err)
	}
	return meta, nil
}

// apiEnvelope is the remote's JSON contract: {"ok":true,"data":...} or
// {"ok":false,"error":{"code","message"}}.
type apiEnvelope struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// postPush uploads chunks to the remote.
func postPush(ctx context.Context, r cloud.Remote, chunks []cloud.Chunk) (cloud.PushResponse, error) {
	var out cloud.PushResponse
	body, err := json.Marshal(cloud.PushRequest{Chunks: chunks})
	if err != nil {
		return out, fmt.Errorf("push: encode request: %w", err)
	}
	if err := doJSON(ctx, r, http.MethodPost, "/sync/push", body, &out); err != nil {
		return out, fmt.Errorf("push: %w", err)
	}
	return out, nil
}

// getPull reads one page of the remote journal after since.
func getPull(ctx context.Context, r cloud.Remote, since int64, limit int) (cloud.PullResponse, error) {
	var out cloud.PullResponse
	path := fmt.Sprintf("/sync/pull?since=%d&limit=%d", since, limit)
	if err := doJSON(ctx, r, http.MethodGet, path, nil, &out); err != nil {
		return out, fmt.Errorf("pull: %w", err)
	}
	return out, nil
}

// doJSON performs one authenticated request and decodes the data of a 2xx
// envelope into out.
func doJSON(ctx context.Context, r cloud.Remote, method, path string, body []byte, out any) error {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	url := strings.TrimSuffix(r.URL, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.Token != "" {
		req.Header.Set("Authorization", "Bearer "+r.Token)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("%s %s: read response: %w", method, path, err)
	}

	var env apiEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 || !env.OK {
		msg := resp.Status
		if env.Error != nil && env.Error.Message != "" {
			msg = env.Error.Message
		}
		return fmt.Errorf("%s %s: %s", method, path, msg)
	}
	if out != nil {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("%s %s: decode response: %w", method, path, err)
		}
	}
	return nil
}

// recordFailure stores the error and schedules the next retry from the
// consecutive-failure count. Status bookkeeping never masks the sync error.
func recordFailure(ctx context.Context, st *store.Store, r cloud.Remote, cause error) {
	key := remoteKey(r)
	failures, err := st.SyncFailures(ctx, key)
	if err != nil {
		failures = 0
	}
	next := time.Now().Add(BackoffFor(failures + 1))
	_ = st.RecordSyncFailure(ctx, key, cause, next)
}

// BackoffFor returns the retry delay after failures consecutive failures: 30s
// doubling up to 30m.
func BackoffFor(failures int) time.Duration {
	return backoffFor(failures, MinBackoff, MaxBackoff)
}

// backoffFor is BackoffFor with configurable bounds.
func backoffFor(failures int, minDelay, maxDelay time.Duration) time.Duration {
	if failures < 1 {
		return minDelay
	}
	d := minDelay
	for i := 1; i < failures; i++ {
		if d >= maxDelay/2 {
			return maxDelay
		}
		d *= 2
	}
	return min(d, maxDelay)
}

// AutoOptions tunes the autosync loop. Zero values take the defaults.
type AutoOptions struct {
	Tick       time.Duration
	Debounce   time.Duration
	MinBackoff time.Duration
	MaxBackoff time.Duration
	// Log receives one line when autosync has to choose a single remote. It
	// defaults to os.Stderr.
	Log io.Writer
}

// withDefaults fills unset options.
func (o AutoOptions) withDefaults() AutoOptions {
	if o.Tick <= 0 {
		o.Tick = defaultTick
	}
	if o.Debounce <= 0 {
		o.Debounce = defaultDebounce
	}
	if o.MinBackoff <= 0 {
		o.MinBackoff = MinBackoff
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = MaxBackoff
	}
	if o.MaxBackoff < o.MinBackoff {
		o.MaxBackoff = o.MinBackoff
	}
	if o.Log == nil {
		o.Log = os.Stderr
	}
	return o
}

// Auto runs the default autosync loop until ctx is done.
func Auto(ctx context.Context, st *store.Store, remotes []cloud.Remote) {
	AutoWithOptions(ctx, st, remotes, AutoOptions{})
}

// AutoWithOptions syncs every remote until ctx is done. Local writes are
// debounced so a burst of saves becomes one sync, and a failing remote is
// retried with exponential backoff while the others keep their cadence.
//
// A push acknowledges mutations for the whole store, so only one remote can be
// a push target. With several remotes configured autosync uses the first one
// and says so on the log; target another with `opencode-mem sync push --remote`.
func AutoWithOptions(ctx context.Context, st *store.Store, remotes []cloud.Remote, opts AutoOptions) {
	if len(remotes) == 0 {
		return
	}
	opts = opts.withDefaults()
	r := remotes[0]
	if len(remotes) > 1 {
		fmt.Fprintf(opts.Log, "autosync: %d remotes configured; syncing only %q (push has one target)\n",
			len(remotes), r.Name)
	}

	failures := 0
	var next time.Time
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		if err := waitQuiet(ctx, st, opts.Debounce); err != nil {
			return
		}
		if wait := time.Until(next); wait > 0 {
			timer.Reset(wait)
			continue
		}
		if err := syncRemote(ctx, st, r); err != nil {
			failures++
			next = time.Now().Add(backoffFor(failures, opts.MinBackoff, opts.MaxBackoff))
		} else {
			failures = 0
			next = time.Now().Add(opts.Tick)
		}
		timer.Reset(max(time.Until(next), 0))
	}
}

// syncRemote pushes then pulls one remote.
func syncRemote(ctx context.Context, st *store.Store, r cloud.Remote) error {
	if err := Push(ctx, st, r); err != nil {
		return err
	}
	return Pull(ctx, st, r)
}

// waitQuiet waits until the pending journal stops growing, so a burst of
// writes is synced once. A probe error never blocks sync.
func waitQuiet(ctx context.Context, st *store.Store, quiet time.Duration) error {
	last := -1
	for {
		var n int
		if err := st.DB.QueryRowContext(ctx, `SELECT count(*) FROM sync_mutations WHERE acked_at IS NULL`).Scan(&n); err != nil {
			return nil
		}
		if n == 0 || n == last {
			return nil
		}
		last = n
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(quiet):
		}
	}
}
