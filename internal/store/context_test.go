package store

import (
	"context"
	"fmt"
	"testing"
)

// contextTestObservation inserts one observation directly and applies an
// optional extra column assignment. It returns the new row's id.
func contextTestObservation(t *testing.T, s *Store, project, scope, title, extra string) int64 {
	t.Helper()
	res, err := s.DB.Exec(
		`INSERT INTO observations(session_id, type, title, content, project, scope)
		 VALUES('manual-save-x', 'decision', ?, 'content', ?, ?)`,
		title, project, scope,
	)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if extra != "" {
		if _, err := s.DB.Exec(`UPDATE observations SET `+extra+` WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func TestContextIncludesPinnedFirstAndHonoursBudget(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a, _ := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "decision", Title: "pinned", Content: "p", Scope: "project"})
	s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "decision", Title: "recent", Content: "r", Scope: "project"})
	s.SetPinned(ctx, a.ID, true)
	hits, _ := s.Context(ctx, "x", 1)
	if len(hits) != 1 || hits[0].Title != "pinned" {
		t.Fatalf("%+v", hits)
	}
}

// TestContextIncludesEveryPinnedRowBeyondBudget pins that the budget only
// limits unpinned fill: both pinned rows come back even with budget 1.
func TestContextIncludesEveryPinnedRowBeyondBudget(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a, _ := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "decision", Title: "pinned a", Content: "a", Scope: "project"})
	b, _ := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "decision", Title: "pinned b", Content: "b", Scope: "project"})
	s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "decision", Title: "unpinned", Content: "u", Scope: "project"})
	s.SetPinned(ctx, a.ID, true)
	s.SetPinned(ctx, b.ID, true)

	hits, err := s.Context(ctx, "x", 1)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, h := range hits {
		got[h.Title] = true
	}
	if len(hits) != 2 || !got["pinned a"] || !got["pinned b"] {
		t.Fatalf("hits = %+v, want both pinned rows", hits)
	}
}

// TestContextVisibilityIsProjectAndGlobal pins the default visibility: the
// project's own rows and global rows, never personal rows or another project's.
func TestContextVisibilityIsProjectAndGlobal(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	contextTestObservation(t, s, "x", "project", "own", "")
	contextTestObservation(t, s, "y", "global", "global", "")
	contextTestObservation(t, s, "x", "personal", "personal", "")
	contextTestObservation(t, s, "y", "project", "other project", "")

	hits, err := s.Context(ctx, "x", 10)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, h := range hits {
		got[h.Title] = true
	}
	if len(hits) != 2 || !got["own"] || !got["global"] {
		t.Fatalf("hits = %+v, want own and global only", hits)
	}
}

// TestContextOrdersUnpinnedByUpdatedAt checks the second sort key: with no
// pinned rows, the most recently updated observation comes first.
func TestContextOrdersUnpinnedByUpdatedAt(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	contextTestObservation(t, s, "x", "project", "older", "updated_at = datetime('now', '-1 hour')")
	contextTestObservation(t, s, "x", "project", "newer", "")

	hits, err := s.Context(ctx, "x", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 || hits[0].Title != "newer" || hits[1].Title != "older" {
		t.Fatalf("hits = %+v, want newer then older", hits)
	}
}

// TestContextComputesStateFromReviewAfter checks that a hit's State reflects
// review_after: past is needs_review, future or absent is active.
func TestContextComputesStateFromReviewAfter(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	contextTestObservation(t, s, "x", "project", "due", "review_after = datetime('now', '-1 day')")
	contextTestObservation(t, s, "x", "project", "later", "review_after = datetime('now', '+1 day')")
	contextTestObservation(t, s, "x", "project", "none", "")

	hits, err := s.Context(ctx, "x", 10)
	if err != nil {
		t.Fatal(err)
	}
	state := map[string]string{}
	for _, h := range hits {
		state[h.Title] = h.State
	}
	if state["due"] != "needs_review" {
		t.Errorf("due State = %q, want needs_review", state["due"])
	}
	if state["later"] != "active" {
		t.Errorf("later State = %q, want active", state["later"])
	}
	if state["none"] != "active" {
		t.Errorf("none State = %q, want active", state["none"])
	}
}

// TestContextStateNormalizesTimestampFormats pins the datetime() normalization:
// an RFC3339 review_after on today's date sorts after the canonical form as raw
// text but is in the past once parsed.
func TestContextStateNormalizesTimestampFormats(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	var today string
	if err := s.DB.QueryRow(`SELECT strftime('%Y-%m-%d', 'now')`).Scan(&today); err != nil {
		t.Fatal(err)
	}
	contextTestObservation(t, s, "x", "project", "rfc3339", "review_after = '"+today+"T00:00:00Z'")

	hits, err := s.Context(ctx, "x", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].State != "needs_review" {
		t.Fatalf("hits = %+v, want one needs_review hit", hits)
	}
}

// TestContextDefaultBudget checks that a non-positive budget falls back to 20.
func TestContextDefaultBudget(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	for i := 0; i < 25; i++ {
		contextTestObservation(t, s, "x", "project", fmt.Sprintf("obs %d", i), "")
	}
	hits, err := s.Context(ctx, "x", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 20 {
		t.Fatalf("len(hits) = %d, want default budget 20", len(hits))
	}
}

// TestContextEmptyProjectSeesOnlyGlobal pins the empty-project behavior: with
// no project there is no per-project view to show, so a project's own rows are
// excluded and only global memories come back.
func TestContextEmptyProjectSeesOnlyGlobal(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	contextTestObservation(t, s, "y", "project", "other project", "")
	contextTestObservation(t, s, "y", "global", "global", "")

	hits, err := s.Context(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Title != "global" {
		t.Fatalf("hits = %+v, want only the global row", hits)
	}
}

// TestContextEmptyStoreReturnsEmptyNonNilSlice keeps callers free of nil checks.
func TestContextEmptyStoreReturnsEmptyNonNilSlice(t *testing.T) {
	s := openTestStore(t)
	hits, err := s.Context(context.Background(), "x", 10)
	if err != nil {
		t.Fatal(err)
	}
	if hits == nil || len(hits) != 0 {
		t.Fatalf("hits = %#v, want non-nil empty slice", hits)
	}
}
