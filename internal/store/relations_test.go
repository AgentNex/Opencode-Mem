package store

import (
	"context"
	"testing"
)

// insertObservation inserts a minimal observation directly and returns its id.
// The save API lives in another task, so relation tests only need rows to point
// at.
func insertObservation(t *testing.T, s *Store, title string) int64 {
	t.Helper()
	res, err := s.DB.Exec(
		`INSERT INTO observations(session_id, type, title, content, project, scope) VALUES(?, ?, ?, ?, ?, ?)`,
		"manual-save-x", "decision", title, title, "x", "project",
	)
	if err != nil {
		t.Fatalf("insert observation %q: %v", title, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("last insert id: %v", err)
	}
	return id
}

func TestJudgePersistsRelation(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a := insertObservation(t, s, "a")
	b := insertObservation(t, s, "b")

	id, err := s.Judge(ctx, a, b, "supersedes", 0.9)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if id <= 0 {
		t.Fatalf("Judge returned id %d", id)
	}

	rels, err := s.Relations(ctx, a)
	if err != nil {
		t.Fatalf("Relations: %v", err)
	}
	if len(rels) != 1 {
		t.Fatalf("expected 1 relation, got %+v", rels)
	}
	r := rels[0]
	if r.JudgmentStatus != "resolved" {
		t.Fatalf("JudgmentStatus = %q, want resolved", r.JudgmentStatus)
	}
	if r.SourceID != a || r.TargetID != b || r.Relation != "supersedes" || r.Confidence != 0.9 {
		t.Fatalf("unexpected relation: %+v", r)
	}
	if r.CreatedAt == "" {
		t.Fatalf("CreatedAt is empty: %+v", r)
	}
}

func TestRelationsMatchesSourceOrTarget(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a := insertObservation(t, s, "a")
	b := insertObservation(t, s, "b")
	c := insertObservation(t, s, "c")

	if _, err := s.Judge(ctx, a, b, "related", 0.5); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Judge(ctx, c, b, "conflicts_with", 0.7); err != nil {
		t.Fatal(err)
	}

	// b is the target of both relations.
	rels, err := s.Relations(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(rels) != 2 {
		t.Fatalf("expected 2 relations touching b, got %+v", rels)
	}

	// a is only the source of one.
	rels, err = s.Relations(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(rels) != 1 || rels[0].Relation != "related" {
		t.Fatalf("unexpected relations for a: %+v", rels)
	}

	// An observation with no relations returns an empty slice.
	rels, err = s.Relations(ctx, insertObservation(t, s, "d"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rels) != 0 {
		t.Fatalf("expected no relations, got %+v", rels)
	}
}

func TestJudgeRejectsUnknownRelation(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a := insertObservation(t, s, "a")
	b := insertObservation(t, s, "b")

	if _, err := s.Judge(ctx, a, b, "invented", 0.5); err == nil {
		t.Fatal("expected error for unknown relation")
	}
	var n int
	if err := s.DB.QueryRow(`SELECT count(*) FROM memory_relations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("invalid relation was persisted (%d rows)", n)
	}
}
