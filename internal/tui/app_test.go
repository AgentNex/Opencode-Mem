package tui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/gentleman-programming/opencode-mem/internal/config"
	"github.com/gentleman-programming/opencode-mem/internal/store"
)

// tuiTestStore opens a Store on a fresh temporary directory for a TUI test.
func tuiTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	s, err := store.Open(config.Config{
		DataDir:        dir,
		DBPath:         filepath.Join(dir, "opencode-mem.db"),
		TokenPath:      filepath.Join(dir, "token"),
		ServerInfoPath: filepath.Join(dir, "server.json"),
		PIDPath:        filepath.Join(dir, "daemon.pid"),
		LogPath:        filepath.Join(dir, "daemon.log"),
		RemotesPath:    filepath.Join(dir, "remotes.json"),
	})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return s
}

// tuiSave stores one observation and fails the test on error.
func tuiSave(t *testing.T, s *store.Store, in store.SaveInput) {
	t.Helper()
	if _, err := s.SaveObservation(context.Background(), in); err != nil {
		t.Fatalf("save observation: %v", err)
	}
}

// tuiKey feeds one message to the model and returns the updated one.
func tuiKey(m tea.Model, msg tea.Msg) tea.Model {
	next, _ := m.Update(msg)
	return next
}

// tuiRunes types s into the model as key runes.
func tuiRunes(m tea.Model, s string) tea.Model {
	return tuiKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
}

func TestSearchViewListsHits(t *testing.T) {
	s := tuiTestStore(t)
	tuiSave(t, s, store.SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "auth bug", Content: "c", Scope: "project"})

	var m tea.Model = New(s, "x")
	m = tuiRunes(m, "/")
	m = tuiRunes(m, "auth")
	if !strings.Contains(m.View(), "auth bug") {
		t.Fatal(m.View())
	}
}

func TestRecentViewListsObservations(t *testing.T) {
	s := tuiTestStore(t)
	tuiSave(t, s, store.SaveInput{SessionID: "manual-save-x", Project: "x", Type: "discovery", Title: "recent finding", Content: "c", Scope: "project"})

	m := New(s, "x")
	if !strings.Contains(m.View(), "recent finding") {
		t.Fatal(m.View())
	}
}

func TestEscClearsSearch(t *testing.T) {
	s := tuiTestStore(t)
	tuiSave(t, s, store.SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "auth bug", Content: "c", Scope: "project"})

	var m tea.Model = New(s, "x")
	m = tuiRunes(m, "/")
	m = tuiRunes(m, "auth")
	m = tuiKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if strings.Contains(m.View(), "search: auth") {
		t.Fatalf("esc did not clear the query:\n%s", m.View())
	}
	if !strings.Contains(m.View(), "auth bug") {
		t.Fatalf("recent list lost the observation:\n%s", m.View())
	}
}

func TestQQuits(t *testing.T) {
	s := tuiTestStore(t)
	m := New(s, "x")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if cmd == nil {
		t.Fatal("q returned no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q did not return tea.Quit")
	}
}

// TestSearchViewScopeVisibility saves one observation per scope and checks what
// the search view shows for project "x". It relies on the store's default
// visibility (SearchQuery.AllScopes false): rows of the project itself plus
// global rows, never personal ones, and a global row saved under another
// project is still visible.
func TestSearchViewScopeVisibility(t *testing.T) {
	s := tuiTestStore(t)
	tuiSave(t, s, store.SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "x project item", Content: "c", Scope: "project"})
	tuiSave(t, s, store.SaveInput{SessionID: "manual-save-y", Project: "y", Type: "bugfix", Title: "y project item", Content: "c", Scope: "project"})
	tuiSave(t, s, store.SaveInput{SessionID: "manual-save-y", Project: "y", Type: "discovery", Title: "y global item", Content: "c", Scope: "global"})
	tuiSave(t, s, store.SaveInput{SessionID: "manual-save-x", Project: "x", Type: "preference", Title: "x personal item", Content: "c", Scope: "personal"})

	var m tea.Model = New(s, "x")
	m = tuiRunes(m, "/")
	m = tuiRunes(m, "item")
	view := m.View()
	for _, want := range []string{"x project item", "y global item"} {
		if !strings.Contains(view, want) {
			t.Errorf("search view is missing %q:\n%s", want, view)
		}
	}
	for _, unwanted := range []string{"y project item", "x personal item"} {
		if strings.Contains(view, unwanted) {
			t.Errorf("search view shows out-of-scope %q:\n%s", unwanted, view)
		}
	}
}

func TestCtrlCQuitsFromFocusedSearch(t *testing.T) {
	s := tuiTestStore(t)
	var m tea.Model = New(s, "x")
	m = tuiRunes(m, "/")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("ctrl+c returned no command while search was focused")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("ctrl+c did not return tea.Quit while search was focused")
	}
}

func TestSpaceAppendsToSearch(t *testing.T) {
	s := tuiTestStore(t)
	tuiSave(t, s, store.SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "auth bug", Content: "c", Scope: "project"})
	var m tea.Model = New(s, "x")
	m = tuiRunes(m, "/")
	m = tuiRunes(m, "auth")
	// KeySpace arrives with no runes; it must still append a space.
	m = tuiKey(m, tea.KeyMsg{Type: tea.KeySpace})
	if !strings.Contains(m.View(), "auth ") {
		t.Fatalf("space was not appended:\n%s", m.View())
	}
}
