package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gentleman-programming/opencode-mem/internal/jsonio"
	"github.com/gentleman-programming/opencode-mem/internal/project"
	"github.com/gentleman-programming/opencode-mem/internal/store"
	"github.com/gentleman-programming/opencode-mem/internal/topic"
)

// api carries the store every route operates on.
type api struct {
	st *store.Store
}

// registerAPIRoutes wires the memory API onto mux. The patterns use Go's
// method-and-wildcard routing, so each method+path pair maps to one handler.
func registerAPIRoutes(mux *http.ServeMux, st *store.Store) {
	a := &api{st: st}

	mux.HandleFunc("POST /observations", a.saveObservation)
	mux.HandleFunc("GET /observations", a.searchObservations)
	mux.HandleFunc("GET /observations/{id}", a.getObservation)
	mux.HandleFunc("PATCH /observations/{id}", a.updateObservation)
	mux.HandleFunc("DELETE /observations/{id}", a.deleteObservation)
	mux.HandleFunc("POST /observations/{id}/pin", a.pinObservation(true))
	mux.HandleFunc("POST /observations/{id}/unpin", a.pinObservation(false))

	mux.HandleFunc("GET /context", a.context)
	mux.HandleFunc("GET /timeline/{id}", a.timeline)

	mux.HandleFunc("POST /prompts", a.savePrompt)
	mux.HandleFunc("GET /prompts", a.searchPrompts)

	mux.HandleFunc("POST /sessions", a.startSession)
	mux.HandleFunc("GET /sessions", a.listSessions)
	mux.HandleFunc("POST /sessions/{id}/end", a.endSession)
	mux.HandleFunc("POST /sessions/{id}/summary", a.summarySession)

	mux.HandleFunc("GET /projects", a.projects)
	mux.HandleFunc("GET /stats", a.stats)
	mux.HandleFunc("GET /suggest-topic-key", suggestTopicKey)
	mux.HandleFunc("POST /relations", a.createRelation)
	mux.HandleFunc("GET /doctor", a.doctor)
}

// --- request and response documents -----------------------------------------

type saveRequest struct {
	Title     string `json:"title"`
	Type      string `json:"type"`
	Content   string `json:"content"`
	Project   string `json:"project"`
	Scope     string `json:"scope"`
	TopicKey  string `json:"topic_key"`
	SessionID string `json:"session_id"`
	Session   string `json:"session"`
}

// sessionID returns the explicit session from either accepted field, or the
// default manual-save session for the project.
func (r saveRequest) sessionID(project string) string {
	if r.SessionID != "" {
		return r.SessionID
	}
	if r.Session != "" {
		return r.Session
	}
	return store.DefaultSessionID(project)
}

type saveResultJSON struct {
	ID             int64  `json:"id"`
	Action         string `json:"action"`
	RevisionCount  int    `json:"revision_count"`
	DuplicateCount int    `json:"duplicate_count"`
}

type hitJSON struct {
	ID        int64   `json:"id"`
	Type      string  `json:"type"`
	Title     string  `json:"title"`
	Snippet   string  `json:"snippet"`
	Project   string  `json:"project"`
	Scope     string  `json:"scope"`
	TopicKey  string  `json:"topic_key"`
	State     string  `json:"state"`
	Rank      float64 `json:"rank"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}

func toHit(h store.SearchHit) hitJSON {
	return hitJSON{
		ID: h.ID, Type: h.Type, Title: h.Title, Snippet: h.Snippet,
		Project: h.Project, Scope: h.Scope, TopicKey: h.TopicKey, State: h.State,
		Rank: h.Rank, CreatedAt: h.CreatedAt, UpdatedAt: h.UpdatedAt,
	}
}

func toHits(hits []store.SearchHit) []hitJSON {
	out := make([]hitJSON, 0, len(hits))
	for _, h := range hits {
		out = append(out, toHit(h))
	}
	return out
}

type versionJSON struct {
	ID            int64  `json:"id"`
	ObservationID int64  `json:"observation_id"`
	Title         string `json:"title"`
	Content       string `json:"content"`
	Version       int    `json:"version"`
	CreatedAt     string `json:"created_at"`
}

type relationJSON struct {
	ID             int64   `json:"id"`
	SourceID       int64   `json:"source_id"`
	TargetID       int64   `json:"target_id"`
	Relation       string  `json:"relation"`
	Confidence     float64 `json:"confidence"`
	JudgmentStatus string  `json:"judgment_status"`
	CreatedAt      string  `json:"created_at"`
}

type detailJSON struct {
	ID        int64          `json:"id"`
	Type      string         `json:"type"`
	Title     string         `json:"title"`
	Snippet   string         `json:"snippet"`
	Project   string         `json:"project"`
	Scope     string         `json:"scope"`
	TopicKey  string         `json:"topic_key"`
	State     string         `json:"state"`
	Rank      float64        `json:"rank"`
	CreatedAt string         `json:"created_at"`
	UpdatedAt string         `json:"updated_at"`
	Content   string         `json:"content"`
	Versions  []versionJSON  `json:"versions"`
	Relations []relationJSON `json:"relations"`
	DeletedAt *string        `json:"deleted_at,omitempty"`
}

func toDetail(d store.ObservationDetail) detailJSON {
	versions := make([]versionJSON, 0, len(d.Versions))
	for _, v := range d.Versions {
		versions = append(versions, versionJSON{
			ID: v.ID, ObservationID: v.ObservationID, Title: v.Title,
			Content: v.Content, Version: v.Version, CreatedAt: v.CreatedAt,
		})
	}
	relations := make([]relationJSON, 0, len(d.Relations))
	for _, rel := range d.Relations {
		relations = append(relations, toRelation(rel))
	}
	return detailJSON{
		ID: d.ID, Type: d.Type, Title: d.Title, Snippet: d.Snippet,
		Project: d.Project, Scope: d.Scope, TopicKey: d.TopicKey, State: d.State,
		Rank: d.Rank, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
		Content: d.Content, Versions: versions, Relations: relations, DeletedAt: d.DeletedAt,
	}
}

func toRelation(rel store.Relation) relationJSON {
	return relationJSON{
		ID: rel.ID, SourceID: rel.SourceID, TargetID: rel.TargetID,
		Relation: rel.Relation, Confidence: rel.Confidence,
		JudgmentStatus: rel.JudgmentStatus, CreatedAt: rel.CreatedAt,
	}
}

type promptJSON struct {
	ID        int64  `json:"id"`
	SessionID string `json:"session_id"`
	Project   string `json:"project"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at"`
}

type sessionJSON struct {
	SessionID string  `json:"session_id"`
	Project   string  `json:"project"`
	Directory string  `json:"directory"`
	StartedAt string  `json:"started_at"`
	EndedAt   *string `json:"ended_at,omitempty"`
	Summary   *string `json:"summary,omitempty"`
}

type projectCountJSON struct {
	Project string `json:"project"`
	Count   int    `json:"count"`
}

type statsJSON struct {
	Total       int                `json:"total"`
	Live        int                `json:"live"`
	Deleted     int                `json:"deleted"`
	Pinned      int                `json:"pinned"`
	NeedsReview int                `json:"needs_review"`
	ByType      map[string]int     `json:"by_type"`
	ByScope     map[string]int     `json:"by_scope"`
	Projects    []projectCountJSON `json:"projects"`
}

func toStats(s store.Stats) statsJSON {
	projects := make([]projectCountJSON, 0, len(s.Projects))
	for _, p := range s.Projects {
		projects = append(projects, projectCountJSON{Project: p.Project, Count: p.Count})
	}
	byType := s.ByType
	if byType == nil {
		byType = map[string]int{}
	}
	byScope := s.ByScope
	if byScope == nil {
		byScope = map[string]int{}
	}
	return statsJSON{
		Total: s.Total, Live: s.Live, Deleted: s.Deleted, Pinned: s.Pinned,
		NeedsReview: s.NeedsReview, ByType: byType, ByScope: byScope, Projects: projects,
	}
}

type doctorJSON struct {
	OK            bool     `json:"ok"`
	SchemaVersion int      `json:"schema_version"`
	Integrity     string   `json:"integrity"`
	FTSOK         bool     `json:"fts_ok"`
	Problems      []string `json:"problems"`
}

// --- observation handlers ----------------------------------------------------

func (a *api) saveObservation(w http.ResponseWriter, r *http.Request) {
	var req saveRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Title == "" || req.Type == "" || req.Content == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "title, type and content are required")
		return
	}
	// The CLI normalizes the project before saving; the HTTP surface must
	// store the same canonical name or the two write different projects.
	projectName := project.Normalize(req.Project)
	res, err := a.st.SaveObservation(r.Context(), store.SaveInput{
		SessionID: req.sessionID(projectName),
		Project:   projectName,
		Type:      req.Type,
		Title:     req.Title,
		Content:   req.Content,
		Scope:     req.Scope,
		TopicKey:  req.TopicKey,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusCreated, saveResultJSON{
		ID: res.ID, Action: res.Action,
		RevisionCount: res.RevisionCount, DuplicateCount: res.DuplicateCount,
	})
}

func (a *api) searchObservations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := queryInt(r, "limit", 20)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	offset, err := queryInt(r, "offset", 0)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	allScopes, err := queryBool(r, "all_scopes")
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	scope := q.Get("scope")
	hits, total, err := a.st.SearchObservations(r.Context(), store.SearchQuery{
		Text:      q.Get("q"),
		Project:   q.Get("project"),
		Type:      q.Get("type"),
		Scope:     scope,
		Limit:     limit,
		Offset:    offset,
		AllScopes: allScopes || scope == "personal",
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusOK, jsonio.List{Items: toHits(hits), Total: total, Limit: limit, Offset: offset})
}

func (a *api) getObservation(w http.ResponseWriter, r *http.Request) {
	id, ok := idFromPath(w, r)
	if !ok {
		return
	}
	detail, err := a.st.GetObservation(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusOK, toDetail(detail))
}

func (a *api) updateObservation(w http.ResponseWriter, r *http.Request) {
	id, ok := idFromPath(w, r)
	if !ok {
		return
	}
	var req struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Title == "" && req.Content == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "at least one of title or content is required")
		return
	}
	if req.Title == "" || req.Content == "" {
		current, err := a.st.GetObservation(r.Context(), id)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		if req.Title == "" {
			req.Title = current.Title
		}
		if req.Content == "" {
			req.Content = current.Content
		}
	}
	detail, err := a.st.UpdateObservation(r.Context(), id, req.Title, req.Content)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusOK, toDetail(detail))
}

func (a *api) deleteObservation(w http.ResponseWriter, r *http.Request) {
	id, ok := idFromPath(w, r)
	if !ok {
		return
	}
	hard, err := queryBool(r, "hard")
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !hard {
		// Surface a missing id as not_found instead of a silent no-op.
		if _, err := a.st.GetObservation(r.Context(), id); err != nil {
			writeStoreError(w, err)
			return
		}
	}
	if err := a.st.DeleteObservation(r.Context(), id, hard); err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusOK, struct {
		ID   int64 `json:"id"`
		Hard bool  `json:"hard"`
	}{ID: id, Hard: hard})
}

func (a *api) pinObservation(pinned bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := idFromPath(w, r)
		if !ok {
			return
		}
		if err := a.st.SetPinned(r.Context(), id, pinned); err != nil {
			writeStoreError(w, err)
			return
		}
		writeData(w, http.StatusOK, struct {
			ID     int64 `json:"id"`
			Pinned bool  `json:"pinned"`
		}{ID: id, Pinned: pinned})
	}
}

// --- context, timeline and stats --------------------------------------------

func (a *api) context(w http.ResponseWriter, r *http.Request) {
	limit, err := queryInt(r, "limit", 20)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	hits, err := a.st.Context(r.Context(), r.URL.Query().Get("project"), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusOK, jsonio.List{Items: toHits(hits), Total: len(hits), Limit: limit, Offset: 0})
}

func (a *api) timeline(w http.ResponseWriter, r *http.Request) {
	id, ok := idFromPath(w, r)
	if !ok {
		return
	}
	hits, err := a.st.Timeline(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusOK, jsonio.List{Items: toHits(hits), Total: len(hits), Limit: len(hits), Offset: 0})
}

func (a *api) stats(w http.ResponseWriter, r *http.Request) {
	s, err := a.st.Stats(r.Context(), r.URL.Query().Get("project"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusOK, toStats(s))
}

func (a *api) projects(w http.ResponseWriter, r *http.Request) {
	s, err := a.st.Stats(r.Context(), "")
	if err != nil {
		writeStoreError(w, err)
		return
	}
	items := make([]projectCountJSON, 0, len(s.Projects))
	for _, p := range s.Projects {
		items = append(items, projectCountJSON{Project: p.Project, Count: p.Count})
	}
	writeData(w, http.StatusOK, jsonio.List{Items: items, Total: len(items), Limit: len(items), Offset: 0})
}

// suggestTopicKey returns the deterministic topic key for a memory type and
// title, so clients can pick a stable key before saving.
func suggestTopicKey(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	typ, title := q.Get("type"), q.Get("title")
	if typ == "" || title == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "type and title are required")
		return
	}
	writeData(w, http.StatusOK, struct {
		TopicKey string `json:"topic_key"`
	}{TopicKey: topic.SuggestTopicKey(typ, title)})
}

// --- prompt handlers ---------------------------------------------------------

func (a *api) savePrompt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content   string `json:"content"`
		Project   string `json:"project"`
		SessionID string `json:"session_id"`
		Session   string `json:"session"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Content == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "content is required")
		return
	}
	sessionID := req.SessionID
	if sessionID == "" {
		sessionID = req.Session
	}
	if sessionID == "" {
		sessionID = store.DefaultSessionID(req.Project)
	}
	id, err := a.st.SavePrompt(r.Context(), sessionID, req.Project, req.Content)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusCreated, struct {
		ID int64 `json:"id"`
	}{ID: id})
}

func (a *api) searchPrompts(w http.ResponseWriter, r *http.Request) {
	limit, err := queryInt(r, "limit", 20)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	q := r.URL.Query()
	prompts, err := a.st.SearchPrompts(r.Context(), q.Get("q"), q.Get("project"), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	items := make([]promptJSON, 0, len(prompts))
	for _, p := range prompts {
		items = append(items, promptJSON{
			ID: p.ID, SessionID: p.SessionID, Project: p.Project,
			Content: p.Content, CreatedAt: p.CreatedAt,
		})
	}
	writeData(w, http.StatusOK, jsonio.List{Items: items, Total: len(items), Limit: limit, Offset: 0})
}

// --- session handlers --------------------------------------------------------

func (a *api) startSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Project   string `json:"project"`
		Directory string `json:"directory"`
	}
	if r.ContentLength != 0 {
		if err := readJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	id, err := a.st.StartSession(r.Context(), req.Project, req.Directory)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusCreated, sessionJSON{
		SessionID: id, Project: req.Project, Directory: req.Directory,
	})
}

func (a *api) listSessions(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	rows, err := a.st.DB.QueryContext(r.Context(),
		`SELECT id, COALESCE(project, ''), COALESCE(directory, ''), COALESCE(started_at, ''), ended_at, summary
		 FROM sessions WHERE (? = '' OR project = ?) ORDER BY started_at DESC, id DESC`,
		project, project)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	defer rows.Close()

	items := []sessionJSON{}
	for rows.Next() {
		var s sessionJSON
		var endedAt, summary sql.NullString
		if err := rows.Scan(&s.SessionID, &s.Project, &s.Directory, &s.StartedAt, &endedAt, &summary); err != nil {
			writeStoreError(w, err)
			return
		}
		s.EndedAt = nullStringPtr(endedAt)
		s.Summary = nullStringPtr(summary)
		items = append(items, s)
	}
	if err := rows.Err(); err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusOK, jsonio.List{Items: items, Total: len(items), Limit: len(items), Offset: 0})
}

func (a *api) endSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "session id is required")
		return
	}
	if err := a.st.EndSession(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusOK, sessionJSON{SessionID: id})
}

func (a *api) summarySession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "session id is required")
		return
	}
	var req struct {
		Summary string `json:"summary"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if strings.TrimSpace(req.Summary) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "summary is required")
		return
	}
	if err := a.st.SummarizeSession(r.Context(), id, req.Summary); err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusOK, sessionJSON{SessionID: id, Summary: &req.Summary})
}

// --- relations and doctor ----------------------------------------------------

func (a *api) createRelation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceID   int64   `json:"source_id"`
		TargetID   int64   `json:"target_id"`
		Relation   string  `json:"relation"`
		Confidence float64 `json:"confidence"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.SourceID <= 0 || req.TargetID <= 0 || req.Relation == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "source_id, target_id and relation are required")
		return
	}
	id, err := a.st.Judge(r.Context(), req.SourceID, req.TargetID, req.Relation, req.Confidence)
	if err != nil {
		// An unknown relation is a bad request; Judge validates the verdict.
		if strings.Contains(err.Error(), "unknown relation") {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusCreated, struct {
		ID int64 `json:"id"`
	}{ID: id})
}

func (a *api) doctor(w http.ResponseWriter, r *http.Request) {
	report, err := a.st.Doctor(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeData(w, http.StatusOK, doctorJSON{
		OK: report.OK, SchemaVersion: report.SchemaVersion, Integrity: report.Integrity,
		FTSOK: report.FTSOK, Problems: report.Problems,
	})
}

// --- shared helpers ----------------------------------------------------------

// readJSON decodes one JSON document from the request body.
func readJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("request body is required")
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain a single JSON document")
	}
	return nil
}

// idFromPath parses the {id} wildcard of the request path. It writes a 400
// response and reports false when the id is not a positive integer.
func idFromPath(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("invalid id %q", raw))
		return 0, false
	}
	return id, true
}

// queryInt reads an optional integer query parameter.
func queryInt(r *http.Request, key string, def int) (int, error) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer, got %q", key, raw)
	}
	return n, nil
}

// queryBool reads an optional boolean query parameter, accepting the forms
// strconv.ParseBool understands (true/false, 1/0).
func queryBool(r *http.Request, key string) (bool, error) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return false, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean, got %q", key, raw)
	}
	return v, nil
}

func nullStringPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	s := ns.String
	return &s
}

// writeStoreError maps a store error to the HTTP status and error envelope.
func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case strings.Contains(err.Error(), "UNIQUE constraint failed"):
		writeError(w, http.StatusConflict, "conflict", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
	}
}
