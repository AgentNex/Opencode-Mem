package store

import (
	"context"
	"fmt"
	"sort"
	"testing"
)

func TestSearchFindsSubstringAndTwoCharQuery(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "Auth nil panic", Content: "token middleware", Scope: "project"})
	for _, q := range []string{"auth", "au"} {
		hits, _, err := s.SearchObservations(ctx, SearchQuery{Text: q, Project: "x", Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 {
			t.Fatalf("query %q: %d hits", q, len(hits))
		}
	}
}

// TestSearchShortMultiTermFallsBackToLike pins that one short term disables
// the trigram index for the whole query. With a 3+ rune total the old code
// used MATCH, where a 2-rune term matched every row (so "go test" returned rows
// without "go") or nothing (so "go db" found nothing). The LIKE fallback must
// agree with a plain substring search.
func TestSearchShortMultiTermFallsBackToLike(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	for _, row := range []struct{ title, content string }{
		{"go test suite", "runs the go test command"},
		{"test only", "a test without the short word"},
		{"go db setup", "go db configuration"},
		{"db only", "database connection"},
	} {
		if _, err := s.SaveObservation(ctx, SaveInput{
			SessionID: "manual-save-x", Project: "x", Type: "bugfix",
			Title: row.title, Content: row.content, Scope: "project",
		}); err != nil {
			t.Fatal(err)
		}
	}

	for _, q := range []string{"go test", "go db"} {
		got, _, err := s.SearchObservations(ctx, SearchQuery{Text: q, Project: "x", Limit: 10})
		if err != nil {
			t.Fatalf("query %q: %v", q, err)
		}
		gotIDs := make([]int64, 0, len(got))
		for _, h := range got {
			gotIDs = append(gotIDs, h.ID)
		}

		rows, err := s.DB.Query(
			`SELECT id FROM observations
			 WHERE deleted_at IS NULL AND (title LIKE ? ESCAPE '\' OR content LIKE ? ESCAPE '\')
			 ORDER BY id`, "%"+q+"%", "%"+q+"%")
		if err != nil {
			t.Fatal(err)
		}
		var wantIDs []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			wantIDs = append(wantIDs, id)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}

		sort.Slice(gotIDs, func(i, j int) bool { return gotIDs[i] < gotIDs[j] })
		if fmt.Sprint(gotIDs) != fmt.Sprint(wantIDs) {
			t.Fatalf("query %q: got ids %v, LIKE finds %v", q, gotIDs, wantIDs)
		}
		if len(gotIDs) != 1 {
			t.Fatalf("query %q: got %d hits, want 1", q, len(gotIDs))
		}
	}
}

func TestSearchScopeFiltering(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "config", Title: "global note", Content: "g", Scope: "global"})
	s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "y", Type: "config", Title: "other project", Content: "o", Scope: "project"})
	hits, _, _ := s.SearchObservations(ctx, SearchQuery{Text: "note", Project: "x", Limit: 10})
	if len(hits) != 1 {
		t.Fatalf("global must be visible in project x: %d", len(hits))
	}
}

func TestSearchHandlesNonASCII(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "discovery", Title: "Café résumé", Content: "naïve façade 日本語", Scope: "project"})
	for _, q := range []string{"café", "日本語", "naïve"} {
		hits, _, err := s.SearchObservations(ctx, SearchQuery{Text: q, Project: "x", Limit: 10})
		if err != nil || len(hits) != 1 {
			t.Fatalf("query %q: %d %v", q, len(hits), err)
		}
	}
}

// TestSearchExcludesSoftDeleted pins the soft-delete rule: a deleted row is
// never returned, and it does not count towards the total either.
func TestSearchExcludesSoftDeleted(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	r, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "gone soon", Content: "visible text", Scope: "project"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE observations SET deleted_at = datetime('now') WHERE id = ?`, r.ID); err != nil {
		t.Fatal(err)
	}
	hits, total, err := s.SearchObservations(ctx, SearchQuery{Text: "visible", Project: "x", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 || total != 0 {
		t.Fatalf("soft-deleted row returned: %d hits, total %d", len(hits), total)
	}
}

// TestSearchPersonalScopeOnlyWithAllScopes pins the default visibility: the
// personal scope is hidden unless AllScopes asks for it.
func TestSearchPersonalScopeOnlyWithAllScopes(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "preference", Title: "private note", Content: "secret", Scope: "personal"}); err != nil {
		t.Fatal(err)
	}
	hits, _, err := s.SearchObservations(ctx, SearchQuery{Text: "private", Project: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("personal scope must be hidden by default: %d", len(hits))
	}
	hits, _, err = s.SearchObservations(ctx, SearchQuery{Text: "private", Project: "x", AllScopes: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("AllScopes must include personal: %d", len(hits))
	}
}

// TestSearchFiltersTypeAndPaginatesWithTotal checks the type filter, the
// limit/offset window and that the returned total counts every match.
func TestSearchFiltersTypeAndPaginatesWithTotal(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: fmt.Sprintf("bug %d", i), Content: "needle", Scope: "project"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "decision", Title: "decision", Content: "needle", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	hits, total, err := s.SearchObservations(ctx, SearchQuery{Text: "needle", Project: "x", Type: "bugfix", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 || total != 3 {
		t.Fatalf("limit/total: %d hits, total %d", len(hits), total)
	}
	hits, total, err = s.SearchObservations(ctx, SearchQuery{Text: "needle", Project: "x", Type: "bugfix", Limit: 2, Offset: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || total != 3 {
		t.Fatalf("offset/total: %d hits, total %d", len(hits), total)
	}
}
