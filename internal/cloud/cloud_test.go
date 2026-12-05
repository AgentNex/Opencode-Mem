package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// cloudOpenTestStore opens a throwaway store backed by a temp directory.
func cloudOpenTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(config.Config{DataDir: dir, DBPath: filepath.Join(dir, "opencode-mem.db")})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// cloudDo sends a request with an optional JSON body and bearer token and
// returns the response plus its body.
func cloudDo(t *testing.T, method, url, token string, body any) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode request: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, data
}

// cloudData unwraps the {"ok":true,"data":...} envelope into T.
func cloudData[T any](t *testing.T, body []byte) T {
	t.Helper()
	var env struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode envelope %q: %v", body, err)
	}
	if !env.OK {
		t.Fatalf("envelope is not ok: %q", body)
	}
	var out T
	if err := json.Unmarshal(env.Data, &out); err != nil {
		t.Fatalf("decode data %q: %v", env.Data, err)
	}
	return out
}

func TestCloudHandlerPushPull(t *testing.T) {
	local, remote := cloudOpenTestStore(t), cloudOpenTestStore(t)
	ctx := context.Background()
	if _, err := local.SaveObservation(ctx, store.SaveInput{
		SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project",
	}); err != nil {
		t.Fatal(err)
	}
	pending, err := local.PendingMutations(ctx, 0)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending = %v, %v", pending, err)
	}

	srv := httptest.NewServer(Handler(remote, "tok"))
	defer srv.Close()

	chunk := Chunk{ID: "chunk-1", Mutations: []ChunkMutation{{
		Entity:     pending[0].Entity,
		EntityKey:  pending[0].EntityKey,
		Op:         pending[0].Op,
		Payload:    pending[0].Payload,
		OccurredAt: pending[0].OccurredAt,
	}}}

	resp, body := cloudDo(t, http.MethodPost, srv.URL+"/sync/push", "tok", PushRequest{Chunks: []Chunk{chunk}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("push status = %d, body %s", resp.StatusCode, body)
	}
	pushed := cloudData[PushResponse](t, body)
	if len(pushed.Accepted) != 1 || pushed.Accepted[0] != "chunk-1" {
		t.Fatalf("accepted = %v", pushed.Accepted)
	}
	if pushed.Head == 0 {
		t.Fatalf("push head = 0")
	}

	// Re-pushing the same chunk is idempotent: it is reported present and no
	// duplicate mutation is stored.
	resp, body = cloudDo(t, http.MethodPost, srv.URL+"/sync/push", "tok", PushRequest{Chunks: []Chunk{chunk}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second push status = %d, body %s", resp.StatusCode, body)
	}
	again := cloudData[PushResponse](t, body)
	if len(again.Accepted) != 0 || len(again.Present) != 1 || again.Present[0] != "chunk-1" {
		t.Fatalf("second push accepted %v present %v", again.Accepted, again.Present)
	}
	var stored int
	if err := remote.DB.QueryRow(`SELECT count(*) FROM sync_mutations`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 1 {
		t.Fatalf("stored mutations = %d, want 1", stored)
	}

	// Pull returns the pushed mutation, and nothing past the head.
	resp, body = cloudDo(t, http.MethodGet, srv.URL+"/sync/pull?since=0", "tok", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pull status = %d, body %s", resp.StatusCode, body)
	}
	pulled := cloudData[PullResponse](t, body)
	if len(pulled.Mutations) != 1 {
		t.Fatalf("pulled %d mutations", len(pulled.Mutations))
	}
	got := pulled.Mutations[0]
	if got.Entity != pending[0].Entity || got.EntityKey != pending[0].EntityKey ||
		got.Op != pending[0].Op || got.Payload != pending[0].Payload {
		t.Fatalf("pulled mutation %+v does not round-trip %+v", got, pending[0])
	}
	if pulled.Head != pushed.Head {
		t.Fatalf("pull head = %d, push head = %d", pulled.Head, pushed.Head)
	}

	resp, body = cloudDo(t, http.MethodGet, srv.URL+"/sync/pull?since="+strconv.FormatInt(pulled.Head, 10), "tok", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tail pull status = %d, body %s", resp.StatusCode, body)
	}
	tail := cloudData[PullResponse](t, body)
	if len(tail.Mutations) != 0 {
		t.Fatalf("tail pull returned %d mutations", len(tail.Mutations))
	}
}

func TestCloudPullPagesThroughJournal(t *testing.T) {
	local, remote := cloudOpenTestStore(t), cloudOpenTestStore(t)
	ctx := context.Background()
	for _, title := range []string{"one", "two", "three"} {
		if _, err := local.SaveObservation(ctx, store.SaveInput{
			SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: title, Content: "c", Scope: "project",
		}); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := local.PendingMutations(ctx, 0)
	if err != nil || len(pending) != 3 {
		t.Fatalf("pending = %d, %v", len(pending), err)
	}

	srv := httptest.NewServer(Handler(remote, "tok"))
	defer srv.Close()

	chunk := Chunk{ID: "chunk-1"}
	for _, m := range pending {
		chunk.Mutations = append(chunk.Mutations, ChunkMutation{
			Entity: m.Entity, EntityKey: m.EntityKey, Op: m.Op, Payload: m.Payload, OccurredAt: m.OccurredAt,
		})
	}
	resp, body := cloudDo(t, http.MethodPost, srv.URL+"/sync/push", "tok", PushRequest{Chunks: []Chunk{chunk}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("push status = %d, body %s", resp.StatusCode, body)
	}

	seen := map[int64]bool{}
	var cursor int64
	pages := 0
	for {
		resp, body := cloudDo(t, http.MethodGet,
			fmt.Sprintf("%s/sync/pull?since=%d&limit=2", srv.URL, cursor), "tok", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("pull status = %d, body %s", resp.StatusCode, body)
		}
		pulled := cloudData[PullResponse](t, body)
		pages++
		if len(pulled.Mutations) > 2 {
			t.Fatalf("page %d has %d mutations, limit was 2", pages, len(pulled.Mutations))
		}
		for _, m := range pulled.Mutations {
			if seen[m.Seq] {
				t.Fatalf("seq %d returned twice", m.Seq)
			}
			seen[m.Seq] = true
		}
		if !pulled.HasMore {
			if pulled.NextCursor != pulled.Head {
				t.Fatalf("last page cursor = %d, head = %d", pulled.NextCursor, pulled.Head)
			}
			break
		}
		if pulled.NextCursor == cursor {
			t.Fatalf("cursor did not advance past %d", cursor)
		}
		cursor = pulled.NextCursor
		if pages > 5 {
			t.Fatal("paging did not terminate")
		}
	}
	if pages != 2 {
		t.Fatalf("pages = %d, want 2", pages)
	}
	if len(seen) != 3 {
		t.Fatalf("saw %d mutations, want 3", len(seen))
	}
}

func TestCloudHandlerRequiresToken(t *testing.T) {
	st := cloudOpenTestStore(t)
	srv := httptest.NewServer(Handler(st, "tok"))
	defer srv.Close()

	for _, tc := range []struct {
		method, path, token string
		body                any
	}{
		{http.MethodGet, "/sync/pull?since=0", "", nil},
		{http.MethodGet, "/sync/pull?since=0", "wrong", nil},
		{http.MethodPost, "/sync/push", "", PushRequest{}},
	} {
		resp, _ := cloudDo(t, tc.method, srv.URL+tc.path, tc.token, tc.body)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s with token %q = %d, want 401", tc.method, tc.path, tc.token, resp.StatusCode)
		}
	}

	// /health stays public.
	resp, body := cloudDo(t, http.MethodGet, srv.URL+"/health", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d, body %s", resp.StatusCode, body)
	}
}

func TestCloudHandlerRejectsBadRequests(t *testing.T) {
	st := cloudOpenTestStore(t)
	srv := httptest.NewServer(Handler(st, "tok"))
	defer srv.Close()

	for _, query := range []string{"since=nope", "since=-1", "limit=0", "limit=nope"} {
		resp, _ := cloudDo(t, http.MethodGet, srv.URL+"/sync/pull?"+query, "tok", nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("pull?%s = %d, want 400", query, resp.StatusCode)
		}
	}

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/sync/push", bytes.NewReader([]byte("{")))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad push body = %d, want 400", resp.StatusCode)
	}
}

func TestRemotesLoadSaveAddRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "remotes.json")

	remotes, err := LoadRemotes(path)
	if err != nil {
		t.Fatalf("LoadRemotes on missing file: %v", err)
	}
	if len(remotes) != 0 {
		t.Fatalf("missing file returned %v", remotes)
	}

	remotes, err = AddRemote(remotes, Remote{Name: "origin", URL: "http://127.0.0.1:8787", Token: "secret"})
	if err != nil {
		t.Fatalf("AddRemote: %v", err)
	}
	remotes, err = AddRemote(remotes, Remote{Name: "backup", URL: "http://example.test", Token: "other"})
	if err != nil {
		t.Fatalf("AddRemote: %v", err)
	}
	if err := SaveRemotes(path, remotes); err != nil {
		t.Fatalf("SaveRemotes: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("remotes.json mode = %o, want 600 (it holds tokens)", perm)
	}

	loaded, err := LoadRemotes(path)
	if err != nil {
		t.Fatalf("LoadRemotes: %v", err)
	}
	if len(loaded) != 2 || loaded[0].Name != "origin" || loaded[1].URL != "http://example.test" {
		t.Fatalf("loaded = %+v", loaded)
	}

	// Adding an existing name updates it in place instead of duplicating it.
	loaded, err = AddRemote(loaded, Remote{Name: "origin", URL: "http://127.0.0.1:9999", Token: "new"})
	if err != nil {
		t.Fatalf("AddRemote update: %v", err)
	}
	if len(loaded) != 2 || loaded[0].URL != "http://127.0.0.1:9999" || loaded[0].Token != "new" {
		t.Fatalf("after update = %+v", loaded)
	}

	loaded, ok := RemoveRemote(loaded, "origin")
	if !ok || len(loaded) != 1 || loaded[0].Name != "backup" {
		t.Fatalf("RemoveRemote = %+v, %v", loaded, ok)
	}
	if _, ok := RemoveRemote(loaded, "missing"); ok {
		t.Fatalf("RemoveRemote reported a missing remote as removed")
	}

	if _, err := AddRemote(loaded, Remote{URL: "http://example.test"}); err == nil {
		t.Fatalf("AddRemote accepted a remote without a name")
	}
}
