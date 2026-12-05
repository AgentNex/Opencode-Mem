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
