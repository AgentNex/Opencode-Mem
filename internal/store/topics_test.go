package store

import (
	"context"
	"testing"
)

func TestTopicUpsertBumpsRevisionAndSupersedes(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	in := SaveInput{SessionID: "manual-save-x", Project: "x", Type: "architecture", Title: "Auth", Content: "v1", Scope: "project", TopicKey: "architecture/auth"}
	a, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatalf("first save: %v", err)
	}
	in.Content = "v2"
	b, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatalf("second save: %v", err)
	}
	if a.ID != b.ID || b.RevisionCount != 2 {
		t.Fatalf("%+v %+v", a, b)
	}
	var n int
	if err := s.DB.QueryRow(`SELECT count(*) FROM observation_versions WHERE observation_id=?`, a.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("versions=%d", n)
	}
	var rel string
	if err := s.DB.QueryRow(`SELECT relation FROM memory_relations WHERE source_id=? AND target_id=?`, a.ID, a.ID).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	if rel != "supersedes" {
		t.Fatalf("relation=%q", rel)
	}
}
