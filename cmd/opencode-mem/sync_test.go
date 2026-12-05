package main

import (
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gentleman-programming/opencode-mem/internal/cloud"
	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// syncCLIOpenRemote opens a relay store and returns it with the remote that
// points at its httptest server.
func syncCLIOpenRemote(t *testing.T, dir, name string) (*store.Store, cloud.Remote) {
	t.Helper()
	st, err := store.Open(config.Config{DataDir: dir, DBPath: filepath.Join(dir, "opencode-mem.db")})
	if err != nil {
		t.Fatalf("open relay store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	srv := httptest.NewServer(cloud.Handler(st, "tok"))
	t.Cleanup(srv.Close)
	return st, cloud.Remote{Name: name, URL: srv.URL, Token: "tok"}
}

// syncCLIJournalCount counts the journal entries a relay holds.
func syncCLIJournalCount(t *testing.T, st *store.Store) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(`SELECT count(*) FROM sync_mutations`).Scan(&n); err != nil {
		t.Fatalf("count journal: %v", err)
	}
	return n
}

func TestSyncPushRequiresRemoteWhenMultiple(t *testing.T) {
	dir := t.TempDir()
	aStore, a := syncCLIOpenRemote(t, filepath.Join(dir, "a"), "a")
	bStore, b := syncCLIOpenRemote(t, filepath.Join(dir, "b"), "b")
	if err := cloud.SaveRemotes(filepath.Join(dir, "remotes.json"), []cloud.Remote{a, b}); err != nil {
		t.Fatalf("save remotes: %v", err)
	}
	save(t, dir, "needs-a-target")

	r := runCLI(t, dir, "sync", "push")
	if r.err == nil {
		t.Fatal("push without --remote succeeded with two remotes configured")
	}
	var ue usageError
	if !errors.As(r.err, &ue) {
		t.Fatalf("want a usage error, got %v", r.err)
	}

	runOK(t, dir, "sync", "push", "--remote", "b")
	if n := syncCLIJournalCount(t, bStore); n != 1 {
		t.Fatalf("remote b journal = %d, want 1", n)
	}
	if n := syncCLIJournalCount(t, aStore); n != 0 {
		t.Fatalf("remote a journal = %d, want 0", n)
	}
}
