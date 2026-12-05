// Package cloud holds the pieces of optional replication: the remotes file
// that names the servers a store syncs with, and the HTTP handler a
// self-hosted remote runs.
//
// Local SQLite is the source of truth. A remote is a durable relay: a store
// pushes its journal to it and another store pulls from it. Chunks are
// idempotent, so retrying a push after a lost response never duplicates data.
package cloud

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/gentleman-programming/opencode-mem/internal/server"
	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// Remote is one named sync server: where it lives and the bearer token that
// authenticates a sync request to it.
type Remote struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Token string `json:"token"`
}

// remotesFile is the on-disk shape of remotes.json. It is an object rather
// than a bare array so the format can grow without breaking old readers.
type remotesFile struct {
	Remotes []Remote `json:"remotes"`
}

// LoadRemotes reads remotes.json. A missing file is not an error: it means no
// remote has been configured yet.
func LoadRemotes(path string) ([]Remote, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read remotes %s: %w", path, err)
	}
	var f remotesFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse remotes %s: %w", path, err)
	}
	return f.Remotes, nil
}

// SaveRemotes writes remotes.json. The file holds bearer tokens, so it is
// created with mode 0600.
func SaveRemotes(path string, rs []Remote) error {
	if rs == nil {
		rs = []Remote{}
	}
	data, err := json.MarshalIndent(remotesFile{Remotes: rs}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode remotes: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create remotes directory: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write remotes %s: %w", path, err)
	}
	// WriteFile only applies the mode when it creates the file; tighten an
	// existing one too, since it may have been created before tokens existed.
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("secure remotes %s: %w", path, err)
	}
	return nil
}

// AddRemote inserts r, or replaces the remote with the same name. A remote
// needs a name and a URL.
func AddRemote(rs []Remote, r Remote) ([]Remote, error) {
	if r.Name == "" {
		return nil, errors.New("remote name is required")
	}
	if r.URL == "" {
		return nil, fmt.Errorf("remote %q needs a URL", r.Name)
	}
	for i := range rs {
		if rs[i].Name == r.Name {
			rs[i] = r
			return rs, nil
		}
	}
	return append(rs, r), nil
}

// RemoveRemote drops the named remote and reports whether it was there.
func RemoveRemote(rs []Remote, name string) ([]Remote, bool) {
	for i := range rs {
		if rs[i].Name == name {
			return append(rs[:i], rs[i+1:]...), true
		}
	}
	return rs, false
}

// ChunkMutation is one journal entry on the wire. Seq is assigned by the
// receiving store and is omitted when pushing.
type ChunkMutation struct {
	Seq        int64  `json:"seq,omitempty"`
	Entity     string `json:"entity"`
	EntityKey  string `json:"entity_key"`
	Op         string `json:"op"`
	Payload    string `json:"payload"`
	OccurredAt string `json:"occurred_at"`
}

// Chunk is a batch of mutations with a client-chosen id. The id is the
// idempotency key: a chunk the remote already holds is reported as present
// instead of being applied twice.
type Chunk struct {
	ID        string          `json:"id"`
	Mutations []ChunkMutation `json:"mutations"`
}

// PushRequest is the body of POST /sync/push.
type PushRequest struct {
	Chunks []Chunk `json:"chunks"`
}

// PushResponse is the data of a successful push. Accepted chunks were stored
// now; Present chunks were stored by an earlier request.
type PushResponse struct {
	Accepted []string `json:"accepted"`
	Present  []string `json:"present"`
	Head     int64    `json:"head"`
}

// PullResponse is the data of GET /sync/pull. Mutations are ordered by Seq;
// Head is the highest journal seq. NextCursor is the cursor to pass as since
// on the next pull, and HasMore reports whether entries beyond it exist.
type PullResponse struct {
	Mutations  []ChunkMutation `json:"mutations"`
	Head       int64           `json:"head"`
	NextCursor int64           `json:"next_cursor"`
	HasMore    bool            `json:"has_more"`
}

// Pull page sizes. A pull returns at most maxPullLimit entries so a long-lived
// relay journal is never loaded into memory in one request.
const (
	defaultPullLimit = 500
	maxPullLimit     = 5000
)

// maxPushBytes bounds a push body so a hostile client cannot exhaust memory.
const maxPushBytes = 64 << 20

// Handler builds the remote server's HTTP handler. Every route except /health
// requires "Authorization: Bearer <token>".
func Handler(st *store.Store, token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", healthHandler(st))
	mux.HandleFunc("POST /sync/push", pushHandler(st))
	mux.HandleFunc("GET /sync/pull", pullHandler(st))
	return server.RequireToken(mux, token)
}

// healthHandler reports whether the remote's database is usable. It is the
// only unauthenticated route.
func healthHandler(st *store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body := struct {
			Status  string `json:"status"`
			Version string `json:"version"`
			DB      bool   `json:"db"`
		}{Status: "ok", Version: server.Version, DB: st.DB.PingContext(r.Context()) == nil}
		status := http.StatusOK
		if !body.DB {
			body.Status = "error"
			status = http.StatusServiceUnavailable
		}
		writeData(w, status, body)
	}
}

// pushHandler stores the mutations of every chunk it has not seen before and
// records the chunk ids for idempotent retries.
func pushHandler(st *store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxPushBytes)
		var req PushRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "push body is not valid JSON")
			return
		}

		for _, chunk := range req.Chunks {
			if chunk.ID == "" {
				writeError(w, http.StatusBadRequest, "invalid_request", "every chunk needs an id")
				return
			}
			for _, m := range chunk.Mutations {
				if m.Entity == "" || m.EntityKey == "" || m.Op == "" {
					writeError(w, http.StatusBadRequest, "invalid_request", "every mutation needs entity, entity_key and op")
					return
				}
			}
		}

		resp := PushResponse{Accepted: []string{}, Present: []string{}}
		tx, err := st.DB.BeginTx(r.Context(), nil)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not store the pushed chunks")
			return
		}
		defer tx.Rollback()

		for _, chunk := range req.Chunks {
			present, err := chunkPresent(r, tx, chunk.ID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "could not store the pushed chunks")
				return
			}
			if present {
				resp.Present = append(resp.Present, chunk.ID)
				continue
			}
			fromSeq, toSeq, err := storeChunk(r, tx, chunk)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "could not store the pushed chunks")
				return
			}
			if _, err := tx.ExecContext(r.Context(),
				`INSERT INTO sync_chunks(id, sha256, count, from_seq, to_seq)
				 VALUES(?, ?, ?, ?, ?)`,
				chunk.ID, chunkDigest(chunk), len(chunk.Mutations), fromSeq, toSeq,
			); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "could not store the pushed chunks")
				return
			}
			resp.Accepted = append(resp.Accepted, chunk.ID)
		}
		if err := tx.Commit(); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not store the pushed chunks")
			return
		}

		resp.Head, err = head(r.Context(), st.DB)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not read the sync head")
			return
		}
		writeData(w, http.StatusOK, resp)
	}
}

// chunkPresent reports whether the chunk id was stored before.
func chunkPresent(r *http.Request, tx *sql.Tx, id string) (bool, error) {
	var one int
	err := tx.QueryRowContext(r.Context(), `SELECT 1 FROM sync_chunks WHERE id = ?`, id).Scan(&one)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	default:
		return false, err
	}
}

// storeChunk appends every mutation of the chunk to the journal and returns
// the seq range it covers.
func storeChunk(r *http.Request, tx *sql.Tx, chunk Chunk) (fromSeq, toSeq int64, err error) {
	for _, m := range chunk.Mutations {
		res, err := tx.ExecContext(r.Context(),
			`INSERT INTO sync_mutations(entity, entity_key, op, payload, occurred_at, acked_at)
			 VALUES(?, ?, ?, ?, COALESCE(NULLIF(?, ''), datetime('now')), datetime('now'))`,
			m.Entity, m.EntityKey, m.Op, m.Payload, m.OccurredAt)
		if err != nil {
			return 0, 0, err
		}
		seq, err := res.LastInsertId()
		if err != nil {
			return 0, 0, err
		}
		if fromSeq == 0 {
			fromSeq = seq
		}
		toSeq = seq
	}
	return fromSeq, toSeq, nil
}

// chunkDigest is the sha256 of a chunk's mutations, stored beside the client
// id so a chunk's contents can be verified later.
func chunkDigest(chunk Chunk) string {
	data, err := json.Marshal(chunk.Mutations)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// pullHandler streams a bounded page of journal entries after since.
func pullHandler(st *store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var since int64
		if raw := r.URL.Query().Get("since"); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n < 0 {
				writeError(w, http.StatusBadRequest, "invalid_request", "since must be a non-negative integer")
				return
			}
			since = n
		}
		limit := defaultPullLimit
		if raw := r.URL.Query().Get("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 {
				writeError(w, http.StatusBadRequest, "invalid_request", "limit must be a positive integer")
				return
			}
			if n > maxPullLimit {
				n = maxPullLimit
			}
			limit = n
		}

		// Read one row past the page to learn whether more entries exist,
		// without counting the whole journal.
		rows, err := st.DB.QueryContext(r.Context(),
			`SELECT seq, entity, entity_key, op, COALESCE(payload, ''), occurred_at
			 FROM sync_mutations WHERE seq > ? ORDER BY seq LIMIT ?`, since, limit+1)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not read the sync journal")
			return
		}
		defer rows.Close()

		resp := PullResponse{Mutations: []ChunkMutation{}, NextCursor: since}
		for rows.Next() {
			var m ChunkMutation
			if err := rows.Scan(&m.Seq, &m.Entity, &m.EntityKey, &m.Op, &m.Payload, &m.OccurredAt); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "could not read the sync journal")
				return
			}
			if len(resp.Mutations) == limit {
				resp.HasMore = true
				break
			}
			resp.Mutations = append(resp.Mutations, m)
			resp.NextCursor = m.Seq
		}
		if err := rows.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not read the sync journal")
			return
		}
		// Release the single connection before asking for the head.
		rows.Close()

		head, err := head(r.Context(), st.DB)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not read the sync head")
			return
		}
		// Never hand back a cursor behind the one the caller already has.
		if head < since {
			head = since
		}
		resp.Head = head
		writeData(w, http.StatusOK, resp)
	}
}

// head returns the highest journal seq, or 0 for an empty journal.
func head(ctx context.Context, db *sql.DB) (int64, error) {
	var n int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(max(seq), 0) FROM sync_mutations`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// writeData writes the success envelope: {"ok":true,"data":...}.
func writeData(w http.ResponseWriter, status int, data any) {
	writeJSON(w, status, struct {
		OK   bool `json:"ok"`
		Data any  `json:"data"`
	}{OK: true, Data: data})
}

// writeError writes the error envelope:
// {"ok":false,"error":{"code":"...","message":"..."}}.
func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, struct {
		OK    bool      `json:"ok"`
		Error errorBody `json:"error"`
	}{OK: false, Error: errorBody{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
