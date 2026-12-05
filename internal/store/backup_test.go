package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupRestoreRoundTrip(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "b.db")
	if err := s.Backup(ctx, f); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	d := openTestStore(t)
	if err := d.Restore(ctx, f); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	hits, _, err := d.SearchObservations(ctx, SearchQuery{Text: "t", Project: "x", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("%d", len(hits))
	}
}

func TestRestoreRebuildsFullTextIndex(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "s1", Project: "x", Type: "discovery", Title: "FTS", Content: "the quick brown fox", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "b.db")
	if err := s.Backup(ctx, f); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	d := openTestStore(t)
	if err := d.Restore(ctx, f); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	hits, _, err := d.SearchObservations(ctx, SearchQuery{Text: "quick", Project: "x", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("after restore: %d FTS hits, want 1", len(hits))
	}
}

func TestRestoreReplacesExistingData(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "s1", Project: "x", Type: "bugfix", Title: "kept", Content: "from backup", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "b.db")
	if err := s.Backup(ctx, f); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	d := openTestStore(t)
	if _, err := d.SaveObservation(ctx, SaveInput{SessionID: "s2", Project: "x", Type: "bugfix", Title: "stale", Content: "only in destination", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Restore(ctx, f); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	hits, _, err := d.SearchObservations(ctx, SearchQuery{Text: "kept", Project: "x", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("restored rows: got %d hits for backed-up memory, want 1", len(hits))
	}
	stale, _, err := d.SearchObservations(ctx, SearchQuery{Text: "stale", Project: "x", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 0 {
		t.Fatalf("restored rows: got %d hits for destination-only memory, want 0", len(stale))
	}
}

func TestRestoreRefusesNewerSchema(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.DB.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "b.db")
	if err := s.Backup(ctx, f); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	d := openTestStore(t)
	err := d.Restore(ctx, f)
	if err == nil {
		t.Fatal("expected restore of a newer schema to fail")
	}
	if !strings.Contains(err.Error(), "newer than this binary") {
		t.Fatalf("unexpected error: %v", err)
	}
}
