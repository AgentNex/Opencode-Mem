package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
)

// LoadOrCreateToken returns the bearer token stored at path, generating a
// 32-byte hex token and writing it with mode 0600 on first use.
func LoadOrCreateToken(path string) (string, error) {
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if token := strings.TrimSpace(string(data)); token != "" {
			if err := tightenTokenMode(path); err != nil {
				return "", err
			}
			return token, nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("read token %s: %w", path, err)
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	token := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(token), 0o600); err != nil {
		return "", fmt.Errorf("write token %s: %w", path, err)
	}
	return token, nil
}

// tightenTokenMode makes an existing token file owner-only. A token readable
// by another user is a leaked bearer token, so broader permissions are
// corrected in place; narrower ones are left alone.
func tightenTokenMode(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat token %s: %w", path, err)
	}
	if perm := info.Mode().Perm(); perm&^0o600 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			return fmt.Errorf("tighten token %s: %w", path, err)
		}
	}
	return nil
}

// RequireToken rejects every request except /health that does not carry
// "Authorization: Bearer <token>". The comparison is constant-time.
func RequireToken(next http.Handler, token string) http.Handler {
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			next.ServeHTTP(w, r)
			return
		}
		got := []byte(r.Header.Get("Authorization"))
		if token == "" || subtle.ConstantTimeCompare(got, want) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="opencode-mem"`)
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid bearer token")
			return
		}
		next.ServeHTTP(w, r)
	})
}
