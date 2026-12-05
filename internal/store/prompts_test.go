package store

import (
	"context"
	"testing"
)

func TestSaveAndSearchPrompts(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	s.SavePrompt(ctx, "manual-save-x", "x", "please fix the auth middleware")
	got, _ := s.SearchPrompts(ctx, "auth", "x", 10)
	if len(got) != 1 {
		t.Fatalf("%d", len(got))
	}
}

func TestSavePromptStoresFieldsAndEnsuresSession(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	id, err := s.SavePrompt(ctx, "manual-save-x", "x", "please fix the auth middleware")
	if err != nil {
		t.Fatal(err)
	}
	if id == 0 {
		t.Fatal("expected a non-zero prompt id")
	}

	got, err := s.SearchPrompts(ctx, "auth", "x", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d prompts, want 1", len(got))
	}
	p := got[0]
	if p.ID != id || p.SessionID != "manual-save-x" || p.Project != "x" {
		t.Fatalf("unexpected prompt: %+v", p)
	}
	if p.Content != "please fix the auth middleware" {
		t.Fatalf("content = %q", p.Content)
	}
	if p.CreatedAt == "" {
		t.Fatal("created_at was not stored")
	}

	var project string
	if err := s.DB.QueryRow(`SELECT project FROM sessions WHERE id = ?`, "manual-save-x").Scan(&project); err != nil {
		t.Fatalf("session not ensured: %v", err)
	}
	if project != "x" {
		t.Fatalf("session project = %q, want x", project)
	}
}

func TestSearchPromptsShortQueryFallsBackToLike(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SavePrompt(ctx, "manual-save-x", "x", "please fix the auth middleware"); err != nil {
		t.Fatal(err)
	}

	// "au" is shorter than a trigram, so the FTS index cannot serve it.
	got, err := s.SearchPrompts(ctx, "au", "x", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d prompts, want 1", len(got))
	}

	got, err = s.SearchPrompts(ctx, "zz", "x", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("got %d prompts, want 0", len(got))
	}
}

// TestSearchPromptsShortMultiTermFallsBackToLike mirrors the observation case:
// a term shorter than a trigram must send the whole query to LIKE instead of
// MATCH, where it would match every row or none.
func TestSearchPromptsShortMultiTermFallsBackToLike(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	for _, content := range []string{
		"go test suite",
		"test without the short word",
		"go db setup",
		"db only",
	} {
		if _, err := s.SavePrompt(ctx, "manual-save-x", "x", content); err != nil {
			t.Fatal(err)
		}
	}

	for q, want := range map[string]string{"go test": "go test suite", "go db": "go db setup"} {
		got, err := s.SearchPrompts(ctx, q, "x", 10)
		if err != nil {
			t.Fatalf("query %q: %v", q, err)
		}
		if len(got) != 1 || got[0].Content != want {
			t.Fatalf("query %q: got %+v, want only %q", q, got, want)
		}
	}
}

func TestSearchPromptsProjectVisibility(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SavePrompt(ctx, "manual-save-x", "x", "deploy notes for project x"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SavePrompt(ctx, "manual-save-y", "y", "deploy notes for project y"); err != nil {
		t.Fatal(err)
	}
	// A NULL project is a global row (imported or legacy) and stays visible
	// from every project.
	if _, err := s.DB.Exec(`INSERT INTO user_prompts(session_id, content, project, created_at) VALUES('legacy', 'deploy notes global', NULL, datetime('now'))`); err != nil {
		t.Fatal(err)
	}

	got, err := s.SearchPrompts(ctx, "deploy notes", "x", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d prompts, want 2 (project x + global): %+v", len(got), got)
	}
	for _, p := range got {
		if p.Project != "x" && p.Project != "" {
			t.Fatalf("unexpected project %q in results", p.Project)
		}
		if p.Content == "deploy notes for project y" {
			t.Fatal("project y leaked into project x search")
		}
	}
}

func TestSearchPromptsLimitAndNewestFirst(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	for _, content := range []string{"shared first", "shared second", "shared third"} {
		if _, err := s.SavePrompt(ctx, "manual-save-x", "x", content); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.SearchPrompts(ctx, "shared", "x", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d prompts, want 2", len(got))
	}
	if got[0].Content != "shared third" || got[1].Content != "shared second" {
		t.Fatalf("unexpected order: %+v", got)
	}
}

func TestSearchPromptsHandlesQuotesAndWildcards(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SavePrompt(ctx, "manual-save-x", "x", `please fix the "auth" bug, 100% done`); err != nil {
		t.Fatal(err)
	}

	// A quote in the query must not break the FTS match expression.
	got, err := s.SearchPrompts(ctx, `"auth"`, "x", 10)
	if err != nil {
		t.Fatalf("quoted query: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("quoted query: got %d prompts, want 1", len(got))
	}

	// LIKE fallback treats % literally instead of as a wildcard.
	got, err = s.SearchPrompts(ctx, "%", "x", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("percent query: got %d prompts, want 1", len(got))
	}
}
