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
	in.Title = "Auth v2"
	in.Content = "v2"
	b, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatalf("second save: %v", err)
	}
	if a.ID != b.ID || b.RevisionCount != 2 {
		t.Fatalf("%+v %+v", a, b)
	}

	// The topic row is the latest revision: the new title and content are
	// stored, and the previous title/content are archived.
	var title, content string
	if err := s.DB.QueryRow(`SELECT title, content FROM observations WHERE id=?`, a.ID).Scan(&title, &content); err != nil {
		t.Fatal(err)
	}
	if title != "Auth v2" || content != "v2" {
		t.Fatalf("live row = %q/%q, want the new revision", title, content)
	}
	var versionTitle, versionContent string
	var version int
	if err := s.DB.QueryRow(`SELECT title, content, version FROM observation_versions WHERE observation_id=?`, a.ID).Scan(&versionTitle, &versionContent, &version); err != nil {
		t.Fatal(err)
	}
	if versionTitle != "Auth" || versionContent != "v1" || version != 1 {
		t.Fatalf("archived version = %d %q/%q", version, versionTitle, versionContent)
	}

	var rel string
	if err := s.DB.QueryRow(`SELECT relation FROM memory_relations WHERE source_id=? AND target_id=?`, a.ID, a.ID).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	if rel != "supersedes" {
		t.Fatalf("relation=%q", rel)
	}
}

func TestTopicUpsertSupersedesRelationIsIdempotent(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	in := SaveInput{SessionID: "manual-save-x", Project: "x", Type: "architecture", Title: "Auth", Content: "v1", Scope: "project", TopicKey: "architecture/auth"}
	a, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatalf("first save: %v", err)
	}
	for _, content := range []string{"v2", "v3"} {
		in.Content = content
		if _, err := s.SaveObservation(ctx, in); err != nil {
			t.Fatalf("save %s: %v", content, err)
		}
	}

	var n int
	if err := s.DB.QueryRow(`SELECT count(*) FROM memory_relations WHERE source_id=? AND target_id=? AND relation='supersedes'`, a.ID, a.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("supersedes relations=%d, want 1", n)
	}
}
