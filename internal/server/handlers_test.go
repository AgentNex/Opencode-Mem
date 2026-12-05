package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// serverRequest sends a request with an optional JSON body through h.
func serverRequest(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// serverEnvelope is the HTTP JSON envelope for decoding in tests.
type serverEnvelope struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// serverDecode decodes the envelope and returns it, failing the test on bad JSON.
func serverDecode(t *testing.T, w *httptest.ResponseRecorder) serverEnvelope {
	t.Helper()
	var env serverEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode %q: %v", w.Body, err)
	}
	return env
}

// serverDecodeData decodes the data field of a successful envelope into T.
func serverDecodeData[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	env := serverDecode(t, w)
	if !env.OK {
		t.Fatalf("envelope not ok: %s", w.Body)
	}
	var data T
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("decode data %q: %v", env.Data, err)
	}
	return data
}

// serverWantStatus asserts the response status, printing the body on failure.
func serverWantStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status = %d, want %d: %s", w.Code, want, w.Body)
	}
}

func TestPostObservationThenSearch(t *testing.T) {
	h := New(testConfig(t), openTestStore(t))
	body := `{"title":"T","type":"bugfix","content":"C","project":"x"}`
	if w := serverRequest(h, "POST", "/observations", "test-token", body); w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	w := do(h, "GET", "/observations?q=T&project=x", "test-token")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"title":"T"`) {
		t.Fatalf("%s", w.Body)
	}
}

// TestPostObservationNormalizesProject pins that the HTTP surface stores the
// same canonical project name the CLI does.
func TestPostObservationNormalizesProject(t *testing.T) {
	h := New(testConfig(t), openTestStore(t))
	w := serverRequest(h, "POST", "/observations", "test-token",
		`{"title":"T","type":"bugfix","content":"C","project":"MyRepo"}`)
	serverWantStatus(t, w, 201)

	w = do(h, "GET", "/observations?q=T&project=myrepo", "test-token")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"project":"myrepo"`) {
		t.Fatalf("search under the normalized name: %s", w.Body)
	}
	if strings.Contains(w.Body.String(), "MyRepo") {
		t.Fatalf("unnormalized project stored: %s", w.Body)
	}
}

func TestObservationCRUDPinDelete(t *testing.T) {
	h := New(testConfig(t), openTestStore(t))

	w := serverRequest(h, "POST", "/observations", "test-token",
		`{"title":"First","type":"bugfix","content":"body","project":"x"}`)
	serverWantStatus(t, w, 201)
	saved := serverDecodeData[struct {
		ID     int64  `json:"id"`
		Action string `json:"action"`
	}](t, w)
	if saved.ID != 1 || saved.Action != "created" {
		t.Fatalf("saved = %+v", saved)
	}

	detail := serverDecodeData[struct {
		Title    string `json:"title"`
		Content  string `json:"content"`
		Versions []any  `json:"versions"`
	}](t, serverRequest(h, "GET", "/observations/1", "test-token", ""))
	if detail.Title != "First" || detail.Content != "body" || len(detail.Versions) != 0 {
		t.Fatalf("detail = %+v", detail)
	}

	updated := serverDecodeData[struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}](t, serverRequest(h, "PATCH", "/observations/1", "test-token", `{"title":"Second"}`))
	if updated.Title != "Second" || updated.Content != "body" {
		t.Fatalf("updated = %+v", updated)
	}

	afterUpdate := serverDecodeData[struct {
		Title    string `json:"title"`
		Versions []struct {
			Title string `json:"title"`
		} `json:"versions"`
	}](t, serverRequest(h, "GET", "/observations/1", "test-token", ""))
	if afterUpdate.Title != "Second" || len(afterUpdate.Versions) != 1 || afterUpdate.Versions[0].Title != "First" {
		t.Fatalf("detail after update = %+v", afterUpdate)
	}

	pinned := serverDecodeData[struct {
		Pinned bool `json:"pinned"`
	}](t, serverRequest(h, "POST", "/observations/1/pin", "test-token", ""))
	if !pinned.Pinned {
		t.Fatal("pin did not report pinned")
	}
	ctx := serverDecodeData[struct {
		Items []struct {
			Title string `json:"title"`
		} `json:"items"`
	}](t, serverRequest(h, "GET", "/context?project=x", "test-token", ""))
	if len(ctx.Items) != 1 || ctx.Items[0].Title != "Second" {
		t.Fatalf("context = %+v", ctx.Items)
	}
	unpinned := serverDecodeData[struct {
		Pinned bool `json:"pinned"`
	}](t, serverRequest(h, "POST", "/observations/1/unpin", "test-token", ""))
	if unpinned.Pinned {
		t.Fatal("unpin did not report unpinned")
	}

	deleted := serverDecodeData[struct {
		ID   int64 `json:"id"`
		Hard bool  `json:"hard"`
	}](t, serverRequest(h, "DELETE", "/observations/1", "test-token", ""))
	if deleted.ID != 1 || deleted.Hard {
		t.Fatalf("delete = %+v", deleted)
	}
	serverWantStatus(t, serverRequest(h, "GET", "/observations/1", "test-token", ""), 404)

	serverWantStatus(t, serverRequest(h, "DELETE", "/observations/1?hard=true", "test-token", ""), 200)
	serverWantStatus(t, serverRequest(h, "GET", "/observations/1", "test-token", ""), 404)
}

func TestObservationErrors(t *testing.T) {
	h := New(testConfig(t), openTestStore(t))

	serverWantStatus(t, serverRequest(h, "POST", "/observations", "test-token", `{not json`), 400)
	serverWantStatus(t, serverRequest(h, "GET", "/observations/abc", "test-token", ""), 400)
	serverWantStatus(t, serverRequest(h, "GET", "/observations/999", "test-token", ""), 404)
	serverWantStatus(t, serverRequest(h, "PATCH", "/observations/999", "test-token", `{"title":"x"}`), 404)
	serverWantStatus(t, serverRequest(h, "POST", "/observations/999/pin", "test-token", ""), 404)
	serverWantStatus(t, serverRequest(h, "POST", "/relations", "test-token",
		`{"source_id":1,"target_id":1,"relation":"bogus"}`), 400)
}

func TestTimelineStatsAndProjectsRoutes(t *testing.T) {
	h := New(testConfig(t), openTestStore(t))
	for _, title := range []string{"One", "Two"} {
		w := serverRequest(h, "POST", "/observations", "test-token",
			`{"title":"`+title+`","type":"bugfix","content":"c","project":"x"}`)
		serverWantStatus(t, w, 201)
	}

	timeline := serverDecodeData[struct {
		Items []struct {
			Title string `json:"title"`
		} `json:"items"`
	}](t, serverRequest(h, "GET", "/timeline/1", "test-token", ""))
	if len(timeline.Items) != 2 || timeline.Items[0].Title != "One" || timeline.Items[1].Title != "Two" {
		t.Fatalf("timeline = %+v", timeline.Items)
	}

	stats := serverDecodeData[struct {
		Live   int            `json:"live"`
		ByType map[string]int `json:"by_type"`
	}](t, serverRequest(h, "GET", "/stats?project=x", "test-token", ""))
	if stats.Live != 2 || stats.ByType["bugfix"] != 2 {
		t.Fatalf("stats = %+v", stats)
	}

	projects := serverDecodeData[struct {
		Items []struct {
			Project string `json:"project"`
		} `json:"items"`
	}](t, serverRequest(h, "GET", "/projects", "test-token", ""))
	if len(projects.Items) != 1 || projects.Items[0].Project != "x" {
		t.Fatalf("projects = %+v", projects.Items)
	}
}

func TestPromptAndSessionRoutes(t *testing.T) {
	h := New(testConfig(t), openTestStore(t))

	saved := serverDecodeData[struct {
		ID int64 `json:"id"`
	}](t, serverRequest(h, "POST", "/prompts", "test-token", `{"content":"hello prompts","project":"x"}`))
	if saved.ID == 0 {
		t.Fatal("prompt save returned no id")
	}
	prompts := serverDecodeData[struct {
		Items []struct {
			Content string `json:"content"`
		} `json:"items"`
	}](t, serverRequest(h, "GET", "/prompts?q=hello&project=x", "test-token", ""))
	if len(prompts.Items) != 1 || prompts.Items[0].Content != "hello prompts" {
		t.Fatalf("prompts = %+v", prompts.Items)
	}

	session := serverDecodeData[struct {
		SessionID string `json:"session_id"`
	}](t, serverRequest(h, "POST", "/sessions", "test-token", `{"project":"y","directory":"/tmp/y"}`))
	if session.SessionID == "" {
		t.Fatal("session start returned no id")
	}
	sessions := serverDecodeData[struct {
		Items []struct {
			SessionID string `json:"session_id"`
		} `json:"items"`
	}](t, serverRequest(h, "GET", "/sessions?project=y", "test-token", ""))
	if len(sessions.Items) != 1 || sessions.Items[0].SessionID != session.SessionID {
		t.Fatalf("sessions = %+v", sessions.Items)
	}

	serverWantStatus(t, serverRequest(h, "POST", "/sessions/"+session.SessionID+"/end", "test-token", ""), 200)
	serverWantStatus(t, serverRequest(h, "POST", "/sessions/"+session.SessionID+"/summary", "test-token",
		`{"summary":"wrapped up"}`), 200)
	serverWantStatus(t, serverRequest(h, "POST", "/sessions/"+session.SessionID+"/summary", "test-token", `{}`), 400)

	// A session can be started with no body: the project and directory are
	// optional.
	serverWantStatus(t, serverRequest(h, "POST", "/sessions", "test-token", ""), 201)
}

func TestSuggestTopicKeyRoute(t *testing.T) {
	h := New(testConfig(t), openTestStore(t))
	got := serverDecodeData[struct {
		TopicKey string `json:"topic_key"`
	}](t, serverRequest(h, "GET", "/suggest-topic-key?type=architecture&title=Auth+Model", "test-token", ""))
	if got.TopicKey != "architecture/auth-model" {
		t.Fatalf("topic key = %q", got.TopicKey)
	}
	serverWantStatus(t, serverRequest(h, "GET", "/suggest-topic-key?type=architecture", "test-token", ""), 400)
	serverWantStatus(t, serverRequest(h, "GET", "/suggest-topic-key?title=Only", "test-token", ""), 400)
	serverWantStatus(t, serverRequest(h, "GET", "/suggest-topic-key", "test-token", ""), 400)
}

func TestRelationsAndDoctorRoutes(t *testing.T) {
	h := New(testConfig(t), openTestStore(t))
	for _, title := range []string{"A", "B"} {
		serverWantStatus(t, serverRequest(h, "POST", "/observations", "test-token",
			`{"title":"`+title+`","type":"decision","content":"c","project":"x"}`), 201)
	}

	rel := serverDecodeData[struct {
		ID int64 `json:"id"`
	}](t, serverRequest(h, "POST", "/relations", "test-token",
		`{"source_id":1,"target_id":2,"relation":"supersedes","confidence":0.9}`))
	if rel.ID == 0 {
		t.Fatal("relation returned no id")
	}
	detail := serverDecodeData[struct {
		Relations []struct {
			Relation string `json:"relation"`
		} `json:"relations"`
	}](t, serverRequest(h, "GET", "/observations/1", "test-token", ""))
	if len(detail.Relations) != 1 || detail.Relations[0].Relation != "supersedes" {
		t.Fatalf("relations = %+v", detail.Relations)
	}

	doctor := serverDecodeData[struct {
		OK       bool     `json:"ok"`
		Problems []string `json:"problems"`
	}](t, serverRequest(h, "GET", "/doctor", "test-token", ""))
	if !doctor.OK || len(doctor.Problems) != 0 {
		t.Fatalf("doctor = %+v", doctor)
	}
}
