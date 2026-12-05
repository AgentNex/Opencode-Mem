package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// tuiViewOpenDetail presses enter on the recent list and returns the model on
// the detail view.
func tuiViewOpenDetail(t *testing.T, m tea.Model) tea.Model {
	t.Helper()
	m = tuiKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.View(), "esc: back") {
		t.Fatalf("enter did not open the detail view:\n%s", m.View())
	}
	return m
}

func TestEnterOpensDetailAndPinToggles(t *testing.T) {
	s := tuiTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, store.SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "body", Scope: "project"}); err != nil {
		t.Fatalf("save: %v", err)
	}

	var m tea.Model = New(s, "x")
	m = tuiViewOpenDetail(t, m)
	if !strings.Contains(m.View(), "body") {
		t.Fatal(m.View())
	}

	m = tuiRunes(m, "p")
	st, err := s.Stats(ctx, "x")
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if st.Pinned != 1 {
		t.Fatalf("pinned = %d, want 1", st.Pinned)
	}

	m = tuiRunes(m, "p")
	st, err = s.Stats(ctx, "x")
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if st.Pinned != 0 {
		t.Fatalf("pinned after second toggle = %d, want 0", st.Pinned)
	}
}

func TestDetailShowsVersionsAndRelations(t *testing.T) {
	s := tuiTestStore(t)
	ctx := context.Background()
	a, err := s.SaveObservation(ctx, store.SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "first", Content: "body v1", Scope: "project"})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	b, err := s.SaveObservation(ctx, store.SaveInput{SessionID: "manual-save-y", Project: "x", Type: "discovery", Title: "second", Content: "other", Scope: "project"})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := s.UpdateObservation(ctx, a.ID, "first updated", "body v2"); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := s.Judge(ctx, a.ID, b.ID, "related", 0.9); err != nil {
		t.Fatalf("judge: %v", err)
	}

	// Search for the updated title so the cursor lands on that observation.
	var m tea.Model = New(s, "x")
	m = tuiRunes(m, "/")
	m = tuiRunes(m, "first updated")
	m = tuiKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	m = tuiViewOpenDetail(t, m)

	view := m.View()
	for _, want := range []string{"body v2", "versions (1)", "v1", "related"} {
		if !strings.Contains(view, want) {
			t.Errorf("detail view is missing %q:\n%s", want, view)
		}
	}
}

func TestDetailTimelineToggle(t *testing.T) {
	s := tuiTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, store.SaveInput{SessionID: "session-one", Project: "x", Type: "bugfix", Title: "timeline alpha", Content: "a", Scope: "project"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := s.SaveObservation(ctx, store.SaveInput{SessionID: "session-one", Project: "x", Type: "discovery", Title: "timeline beta", Content: "b", Scope: "project"}); err != nil {
		t.Fatalf("save: %v", err)
	}

	var m tea.Model = New(s, "x")
	m = tuiViewOpenDetail(t, m)
	m = tuiRunes(m, "t")

	view := m.View()
	for _, want := range []string{"timeline alpha", "timeline beta"} {
		if !strings.Contains(view, want) {
			t.Errorf("timeline is missing %q:\n%s", want, view)
		}
	}

	// Esc goes back to the detail view, not all the way to the list.
	m = tuiKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if !strings.Contains(m.View(), "esc: back") {
		t.Fatalf("esc did not return to detail:\n%s", m.View())
	}
}

func TestDeleteAsksForConfirmation(t *testing.T) {
	s := tuiTestStore(t)
	ctx := context.Background()
	a, err := s.SaveObservation(ctx, store.SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "doomed", Content: "body", Scope: "project"})
	if err != nil {
		t.Fatalf("save: %v", err)
	}

	var m tea.Model = New(s, "x")
	m = tuiViewOpenDetail(t, m)

	// d only asks; n cancels and the observation is still there.
	m = tuiRunes(m, "d")
	if !strings.Contains(m.View(), "delete this observation? y/n") {
		t.Fatalf("d did not ask for confirmation:\n%s", m.View())
	}
	m = tuiRunes(m, "n")
	if _, err := s.GetObservation(ctx, a.ID); err != nil {
		t.Fatalf("n deleted the observation: %v", err)
	}

	// d then y soft-deletes and returns to the list.
	m = tuiRunes(m, "d")
	m = tuiRunes(m, "y")
	if _, err := s.GetObservation(ctx, a.ID); err == nil {
		t.Fatal("y did not soft-delete the observation")
	}
	if strings.Contains(m.View(), "doomed") {
		t.Fatalf("deleted observation still in the list:\n%s", m.View())
	}
}

func TestStatsViewRendersStoreStats(t *testing.T) {
	s := tuiTestStore(t)
	tuiSave(t, s, store.SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "one", Content: "c", Scope: "project"})
	tuiSave(t, s, store.SaveInput{SessionID: "manual-save-x", Project: "x", Type: "discovery", Title: "two", Content: "c", Scope: "global"})

	var m tea.Model = New(s, "x")
	m = tuiRunes(m, "t")
	view := m.View()
	for _, want := range []string{"live 2", "by type", "bugfix", "discovery", "projects", "x"} {
		if !strings.Contains(view, want) {
			t.Errorf("stats view is missing %q:\n%s", want, view)
		}
	}
}
