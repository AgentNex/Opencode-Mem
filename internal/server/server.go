// Package server exposes the memory store over HTTP: the handler tree, bearer
// authentication, and the health check.
package server

import (
	"encoding/json"
	"net/http"

	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// Version is the server version reported by /health. It can be overridden at
// build time with -ldflags "-X .../internal/server.Version=...".
var Version = "dev"

// New builds the HTTP handler for the memory API. Every route except /health
// requires the bearer token stored at cfg.TokenPath.
func New(cfg config.Config, st *store.Store) http.Handler {
	token, err := LoadOrCreateToken(cfg.TokenPath)
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeError(w, http.StatusInternalServerError, "token_unavailable", "could not load the server token")
		})
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", healthHandler(st))
	// Placeholder until the memory API handlers land; it exists so the auth
	// layer has an authenticated route to guard.
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, r *http.Request) {
		writeData(w, http.StatusOK, map[string]any{})
	})

	return RequireToken(mux, token)
}

// healthHandler reports whether the database and its full-text indexes are
// usable. It is the only unauthenticated route.
func healthHandler(st *store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body := struct {
			Status  string `json:"status"`
			Version string `json:"version"`
			DB      bool   `json:"db"`
			FTS     bool   `json:"fts"`
		}{Status: "ok", Version: Version, DB: st.DB.PingContext(r.Context()) == nil}
		if body.DB {
			var n int
			err := st.DB.QueryRowContext(r.Context(),
				`SELECT count(*) FROM sqlite_master WHERE name IN ('observations_fts','prompts_fts')`).Scan(&n)
			body.FTS = err == nil && n == 2
		}
		status := http.StatusOK
		if !body.DB || !body.FTS {
			body.Status = "error"
			status = http.StatusServiceUnavailable
		}
		writeData(w, status, body)
	}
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
