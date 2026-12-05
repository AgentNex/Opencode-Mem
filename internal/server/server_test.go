package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// testConfig returns a Config in a fresh temporary directory with the test
// bearer token already written to TokenPath.
func testConfig(t *testing.T) config.Config {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{
		DataDir:        dir,
		DBPath:         filepath.Join(dir, "opencode-mem.db"),
		TokenPath:      filepath.Join(dir, "token"),
		ServerInfoPath: filepath.Join(dir, "server.json"),
		PIDPath:        filepath.Join(dir, "daemon.pid"),
		LogPath:        filepath.Join(dir, "daemon.log"),
		RemotesPath:    filepath.Join(dir, "remotes.json"),
	}
	if err := os.WriteFile(cfg.TokenPath, []byte("test-token"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	return cfg
}

// openTestStore opens a Store on a temporary directory and closes it at the
// end of the test.
func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(testConfig(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

// do sends a request through h and records the response. An empty token
// leaves the Authorization header off.
func do(h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestHealthIsPublicAndOthersRequireToken(t *testing.T) {
	h := New(testConfig(t), openTestStore(t))
	if w := do(h, "GET", "/health", ""); w.Code != 200 {
		t.Fatalf("health %d", w.Code)
	}
	if w := do(h, "GET", "/stats", ""); w.Code != 401 {
		t.Fatalf("stats %d", w.Code)
	}
	if w := do(h, "GET", "/stats", "test-token"); w.Code != 200 {
		t.Fatalf("stats with token %d", w.Code)
	}
}

func TestHealthReportsDatabaseAndFTS(t *testing.T) {
	h := New(testConfig(t), openTestStore(t))
	w := do(h, "GET", "/health", "")
	if w.Code != http.StatusOK {
		t.Fatalf("health %d %s", w.Code, w.Body)
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Status  string `json:"status"`
			Version string `json:"version"`
			DB      bool   `json:"db"`
			FTS     bool   `json:"fts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode %q: %v", w.Body, err)
	}
	if !env.OK || env.Data.Status != "ok" || env.Data.Version == "" || !env.Data.DB || !env.Data.FTS {
		t.Fatalf("unexpected health body %s", w.Body)
	}
}

func TestRequireTokenRejectsBadCredentials(t *testing.T) {
	h := New(testConfig(t), openTestStore(t))
	cases := []struct {
		name   string
		header string
	}{
		{"missing", ""},
		{"wrong token", "Bearer not-the-token"},
		{"wrong scheme", "Basic test-token"},
		{"token without scheme", "test-token"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/stats", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", w.Code)
			}
			var env struct {
				OK    bool `json:"ok"`
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode %q: %v", w.Body, err)
			}
			if env.OK || env.Error.Code == "" || env.Error.Message == "" {
				t.Fatalf("unexpected error envelope %s", w.Body)
			}
		})
	}
}

// TestLoadOrCreateTokenTightensExistingFile pins that an existing token file
// with broader permissions is chmodded to 0600 while keeping its token.
func TestLoadOrCreateTokenTightensExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("existing-token"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	token, err := LoadOrCreateToken(path)
	if err != nil {
		t.Fatal(err)
	}
	if token != "existing-token" {
		t.Fatalf("token = %q, want the existing one", token)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("token file mode = %o, want 600", perm)
	}
}

func TestLoadOrCreateTokenCreatesPrivateStableToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	token, err := LoadOrCreateToken(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 64 {
		t.Fatalf("token length = %d, want 64 hex chars", len(token))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("token file mode = %o, want 600", perm)
	}
	again, err := LoadOrCreateToken(path)
	if err != nil {
		t.Fatal(err)
	}
	if again != token {
		t.Fatalf("second load = %q, want the same token %q", again, token)
	}
}
