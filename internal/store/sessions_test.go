package store

import (
	"context"
	"strings"
	"testing"
)

func TestEnsureSessionIsIdempotent(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a, err := s.EnsureSession(ctx, "manual-save-x", "x", "/tmp/x")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.EnsureSession(ctx, "manual-save-x", "x", "/tmp/x")
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatal("session id changed")
	}
	var n int
	if err := s.DB.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("got %d sessions", n)
	}
}

func TestEnsureSessionUpdatesProject(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.EnsureSession(ctx, "manual-save-x", "x", "/tmp/x"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnsureSession(ctx, "manual-save-x", "y", "/tmp/x"); err != nil {
		t.Fatal(err)
	}
	var project string
	if err := s.DB.QueryRow(`SELECT project FROM sessions WHERE id = ?`, "manual-save-x").Scan(&project); err != nil {
		t.Fatal(err)
	}
	if project != "y" {
		t.Fatalf("project = %q, want y", project)
	}
}

func TestStartSessionReturnsUniqueID(t *testing.T) {
	s := openTestStore(t)
	a, err := s.StartSession(context.Background(), "x", "/tmp/x")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.StartSession(context.Background(), "x", "/tmp/x")
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("ids must differ")
	}
	if !strings.HasPrefix(a, "sess-") {
		t.Fatalf("id %q does not have sess- prefix", a)
	}
	var n int
	if err := s.DB.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("got %d sessions, want 2", n)
	}
}

func TestEndSessionStampsEndedAt(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	id, err := s.StartSession(ctx, "x", "/tmp/x")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EndSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	var endedAt *string
	if err := s.DB.QueryRow(`SELECT ended_at FROM sessions WHERE id = ?`, id).Scan(&endedAt); err != nil {
		t.Fatal(err)
	}
	if endedAt == nil || *endedAt == "" {
		t.Fatal("ended_at not set")
	}
}

func TestSummarizeSessionSetsSummary(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	id, err := s.StartSession(ctx, "x", "/tmp/x")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SummarizeSession(ctx, id, "did the thing"); err != nil {
		t.Fatal(err)
	}
	var summary string
	if err := s.DB.QueryRow(`SELECT summary FROM sessions WHERE id = ?`, id).Scan(&summary); err != nil {
		t.Fatal(err)
	}
	if summary != "did the thing" {
		t.Fatalf("summary = %q, want %q", summary, "did the thing")
	}
}

func TestDefaultSessionID(t *testing.T) {
	if got := DefaultSessionID("opencode-mem"); got != "manual-save-opencode-mem" {
		t.Fatalf("DefaultSessionID = %q, want manual-save-opencode-mem", got)
	}
}
