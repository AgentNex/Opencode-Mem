package sync

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gentleman-programming/opencode-mem/internal/cloud"
	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// syncClientOpenTestStore opens a throwaway store backed by a temp directory.
func syncClientOpenTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(config.Config{DataDir: dir, DBPath: filepath.Join(dir, "opencode-mem.db")})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// syncClientServer serves a real cloud relay over the given store and returns
// the remote that points at it.
func syncClientServer(t *testing.T, remote *store.Store, token string) cloud.Remote {
	t.Helper()
	return syncClientNamedServer(t, remote, token, "origin")
}

// syncClientNamedServer is syncClientServer with an explicit remote name.
func syncClientNamedServer(t *testing.T, remote *store.Store, token, name string) cloud.Remote {
	t.Helper()
	srv := httptest.NewServer(cloud.Handler(remote, token))
	t.Cleanup(srv.Close)
	return cloud.Remote{Name: name, URL: srv.URL, Token: token}
}

// syncClientSave stores one observation and fails the test on error.
func syncClientSave(t *testing.T, st *store.Store, title string) {
	t.Helper()
	if _, err := st.SaveObservation(context.Background(), store.SaveInput{
		SessionID: "manual-save-" + title, Project: "x", Type: "bugfix",
		Title: title, Content: "content of " + title, Scope: "project",
	}); err != nil {
		t.Fatalf("save %q: %v", title, err)
	}
}

// syncClientObservationCount counts the observations a store holds.
func syncClientObservationCount(t *testing.T, st *store.Store) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(`SELECT count(*) FROM observations`).Scan(&n); err != nil {
		t.Fatalf("count observations: %v", err)
	}
	return n
}

// syncClientPending counts the unacknowledged journal entries of a store.
func syncClientPending(t *testing.T, st *store.Store) int {
	t.Helper()
	m, err := st.PendingMutations(context.Background(), 0)
	if err != nil {
		t.Fatalf("pending mutations: %v", err)
	}
	return len(m)
}

// syncClientJournalCount counts the journal entries a store holds.
func syncClientJournalCount(t *testing.T, st *store.Store) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(`SELECT count(*) FROM sync_mutations`).Scan(&n); err != nil {
		t.Fatalf("count journal: %v", err)
	}
	return n
}

func TestPushMarksMutationsAcked(t *testing.T) {
	st, remote := syncClientOpenTestStore(t), syncClientOpenTestStore(t)
	ctx := context.Background()
	syncClientSave(t, st, "x")
	r := syncClientServer(t, remote, "tok")

	if err := Push(ctx, st, r); err != nil {
		t.Fatalf("push: %v", err)
	}
	if n := syncClientPending(t, st); n != 0 {
		t.Fatalf("still pending: %d", n)
	}
	if got := syncClientJournalCount(t, remote); got != 1 {
		t.Fatalf("remote journal entries = %d, want 1", got)
	}
}

func TestPushAcksChunksTheRemoteAlreadyHas(t *testing.T) {
	st, remote := syncClientOpenTestStore(t), syncClientOpenTestStore(t)
	ctx := context.Background()
	syncClientSave(t, st, "x")

	// Pre-seed the remote with the exact chunk the local export will produce,
	// so the relay answers "present" instead of storing it again.
	dir := t.TempDir()
	manifest, err := st.Export(ctx, dir)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if len(manifest.Chunks) != 1 {
		t.Fatalf("chunks = %d, want 1", len(manifest.Chunks))
	}
	meta := manifest.Chunks[0]
	if _, err := remote.DB.Exec(
		`INSERT INTO sync_chunks(id, sha256, count, from_seq, to_seq) VALUES(?, ?, ?, ?, ?)`,
		meta.ID, meta.SHA256, meta.Count, meta.FromSeq, meta.ToSeq,
	); err != nil {
		t.Fatalf("seed remote chunk: %v", err)
	}

	r := syncClientServer(t, remote, "tok")
	if err := Push(ctx, st, r); err != nil {
		t.Fatalf("push: %v", err)
	}
	if n := syncClientPending(t, st); n != 0 {
		t.Fatalf("still pending: %d", n)
	}
}

func TestPushKeepsMutationsPendingOnAuthFailure(t *testing.T) {
	st, remote := syncClientOpenTestStore(t), syncClientOpenTestStore(t)
	ctx := context.Background()
	syncClientSave(t, st, "x")
	r := syncClientServer(t, remote, "tok")
	r.Token = "wrong"

	if err := Push(ctx, st, r); err == nil {
		t.Fatal("push with a bad token succeeded")
	}
	if n := syncClientPending(t, st); n != 1 {
		t.Fatalf("pending after failed push = %d, want 1", n)
	}
	stt, err := st.SyncStatus(ctx, r.Name)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if stt.State != "error" || stt.LastError == "" || stt.NextRetry == "" {
		t.Fatalf("status after failure = %+v", stt)
	}
}

func TestPullImportsRemoteObservations(t *testing.T) {
	local, remote := syncClientOpenTestStore(t), syncClientOpenTestStore(t)
	ctx := context.Background()
	syncClientSave(t, remote, "from-remote")
	r := syncClientServer(t, remote, "tok")

	if err := Pull(ctx, local, r); err != nil {
		t.Fatalf("pull: %v", err)
	}
	if got := syncClientObservationCount(t, local); got != 1 {
		t.Fatalf("local observations = %d, want 1", got)
	}
	var title string
	if err := local.DB.QueryRow(`SELECT title FROM observations`).Scan(&title); err != nil {
		t.Fatalf("read local title: %v", err)
	}
	if title != "from-remote" {
		t.Fatalf("title = %q, want from-remote", title)
	}
}

func TestPullResumesFromCursor(t *testing.T) {
	local, remote := syncClientOpenTestStore(t), syncClientOpenTestStore(t)
	ctx := context.Background()
	syncClientSave(t, remote, "first")
	r := syncClientServer(t, remote, "tok")

	if err := Pull(ctx, local, r); err != nil {
		t.Fatalf("first pull: %v", err)
	}
	cursor, err := local.PullCursor(ctx, r.Name)
	if err != nil {
		t.Fatalf("cursor: %v", err)
	}
	if cursor == 0 {
		t.Fatal("cursor did not advance after the first pull")
	}

	syncClientSave(t, remote, "second")
	if err := Pull(ctx, local, r); err != nil {
		t.Fatalf("second pull: %v", err)
	}
	if got := syncClientObservationCount(t, local); got != 2 {
		t.Fatalf("local observations after second pull = %d, want 2", got)
	}
}

func TestPullTwiceIsIdempotent(t *testing.T) {
	local, remote := syncClientOpenTestStore(t), syncClientOpenTestStore(t)
	ctx := context.Background()
	syncClientSave(t, remote, "once")
	r := syncClientServer(t, remote, "tok")

	for i := 0; i < 2; i++ {
		if err := Pull(ctx, local, r); err != nil {
			t.Fatalf("pull %d: %v", i+1, err)
		}
	}
	if got := syncClientObservationCount(t, local); got != 1 {
		t.Fatalf("local observations = %d, want 1", got)
	}
}

func TestStatusReportsSuccess(t *testing.T) {
	st, remote := syncClientOpenTestStore(t), syncClientOpenTestStore(t)
	ctx := context.Background()
	syncClientSave(t, st, "x")
	r := syncClientServer(t, remote, "tok")

	if err := Push(ctx, st, r); err != nil {
		t.Fatalf("push: %v", err)
	}
	stt, err := st.SyncStatus(ctx, r.Name)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if stt.State != "ok" || stt.LastSuccess == "" || stt.NextRetry != "" {
		t.Fatalf("status after success = %+v", stt)
	}
}

func TestStatusOfUnknownRemoteIsIdle(t *testing.T) {
	st := syncClientOpenTestStore(t)
	stt, err := st.SyncStatus(context.Background(), "nope")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if stt.State != "idle" {
		t.Fatalf("state = %q, want idle", stt.State)
	}
}

func TestBackoffForDoublesAndCaps(t *testing.T) {
	cases := []struct {
		failures int
		want     time.Duration
	}{
		{0, 30 * time.Second},
		{1, 30 * time.Second},
		{2, time.Minute},
		{3, 2 * time.Minute},
		{4, 4 * time.Minute},
		{5, 8 * time.Minute},
		{6, 16 * time.Minute},
		{7, 30 * time.Minute},
		{8, 30 * time.Minute},
		{100, 30 * time.Minute},
	}
	for _, c := range cases {
		if got := BackoffFor(c.failures); got != c.want {
			t.Errorf("BackoffFor(%d) = %s, want %s", c.failures, got, c.want)
		}
	}
}

func TestAutoSyncsThenStops(t *testing.T) {
	local, remote := syncClientOpenTestStore(t), syncClientOpenTestStore(t)
	syncClientSave(t, remote, "pulled-by-auto")
	r := syncClientServer(t, remote, "tok")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		AutoWithOptions(ctx, local, []cloud.Remote{r}, AutoOptions{
			Tick:       time.Hour,
			Debounce:   time.Millisecond,
			MinBackoff: time.Second,
			MaxBackoff: time.Minute,
		})
	}()

	deadline := time.Now().Add(5 * time.Second)
	for syncClientObservationCount(t, local) == 0 {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("autosync never pulled the remote observation")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("autosync did not stop after cancellation")
	}
}

func TestAutoUsesOnlyFirstRemote(t *testing.T) {
	local, first, second := syncClientOpenTestStore(t), syncClientOpenTestStore(t), syncClientOpenTestStore(t)
	syncClientSave(t, first, "from-first")
	syncClientSave(t, second, "from-second")
	r1 := syncClientNamedServer(t, first, "tok", "first")
	r2 := syncClientNamedServer(t, second, "tok", "second")

	var log strings.Builder
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		AutoWithOptions(ctx, local, []cloud.Remote{r1, r2}, AutoOptions{
			Tick:       time.Hour,
			Debounce:   time.Millisecond,
			MinBackoff: time.Second,
			MaxBackoff: time.Minute,
			Log:        &log,
		})
	}()

	deadline := time.Now().Add(5 * time.Second)
	for syncClientObservationCount(t, local) == 0 {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("autosync never pulled from the first remote")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("autosync did not stop after cancellation")
	}

	var title string
	if err := local.DB.QueryRow(`SELECT title FROM observations`).Scan(&title); err != nil {
		t.Fatalf("read title: %v", err)
	}
	if title != "from-first" {
		t.Fatalf("pulled %q, want from-first", title)
	}
	if cursor, err := local.PullCursor(context.Background(), "second"); err != nil || cursor != 0 {
		t.Fatalf("second remote cursor = %d, %v; want 0", cursor, err)
	}
	if !strings.Contains(log.String(), `syncing only "first"`) {
		t.Fatalf("log = %q, want a note that only the first remote is synced", log.String())
	}
}
