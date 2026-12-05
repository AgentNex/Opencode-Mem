package store

import (
	"context"
	"errors"
	"testing"
)

func TestGetTimelineUpdateDelete(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a, _ := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t1", Content: "c1", Scope: "project"})
	b, _ := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t2", Content: "c2", Scope: "project"})
	tl, _ := s.Timeline(ctx, a.ID)
	if len(tl) != 2 || tl[0].ID != a.ID && tl[1].ID != b.ID {
		t.Fatalf("%+v", tl)
	}
	s.UpdateObservation(ctx, a.ID, "t1b", "c1b")
	d, _ := s.GetObservation(ctx, a.ID)
	if d.Title != "t1b" || len(d.Versions) != 1 {
		t.Fatalf("%+v", d)
	}
	s.DeleteObservation(ctx, a.ID, false)
	if _, err := s.GetObservation(ctx, a.ID); err == nil {
		t.Fatal("soft-deleted must not resolve")
	}
}

func TestGetObservationReturnsContentVersionsAndRelations(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "old", Content: "old body", Scope: "project"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "other", Content: "other body", Scope: "project"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Judge(ctx, a.ID, b.ID, "related", 0.9); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateObservation(ctx, a.ID, "new", "new body"); err != nil {
		t.Fatal(err)
	}

	d, err := s.GetObservation(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Content != "new body" || d.Title != "new" {
		t.Fatalf("detail = %+v", d)
	}
	if len(d.Versions) != 1 || d.Versions[0].Title != "old" || d.Versions[0].Content != "old body" {
		t.Fatalf("versions = %+v", d.Versions)
	}
	if len(d.Relations) != 1 || d.Relations[0].TargetID != b.ID || d.Relations[0].Relation != "related" {
		t.Fatalf("relations = %+v", d.Relations)
	}
	if d.DeletedAt != nil {
		t.Fatalf("live observation has deleted_at %v", *d.DeletedAt)
	}
	if d.Project != "x" || d.Scope != "project" || d.Type != "bugfix" {
		t.Fatalf("embedded hit = %+v", d.SearchHit)
	}
	if d.State != "active" {
		t.Fatalf("state = %q, want active", d.State)
	}
}

func TestGetObservationMissingIsErrNoRows(t *testing.T) {
	s := openTestStore(t)
	_, err := s.GetObservation(context.Background(), 999)
	if !errors.Is(err, errObservationNotFound) {
		t.Fatalf("err = %v, want errObservationNotFound", err)
	}
}

func TestTimelineExcludesSoftDeletedAndOtherSessions(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a, err := s.SaveObservation(ctx, SaveInput{SessionID: "detail-s1", Project: "x", Type: "bugfix", Title: "a", Content: "a", Scope: "project"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.SaveObservation(ctx, SaveInput{SessionID: "detail-s1", Project: "x", Type: "bugfix", Title: "b", Content: "b", Scope: "project"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "detail-s2", Project: "x", Type: "bugfix", Title: "c", Content: "c", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteObservation(ctx, a.ID, false); err != nil {
		t.Fatal(err)
	}
	tl, err := s.Timeline(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tl) != 1 || tl[0].ID != b.ID {
		t.Fatalf("timeline = %+v", tl)
	}
	if empty, err := s.Timeline(ctx, 999); err != nil || len(empty) != 0 {
		t.Fatalf("timeline for missing id = %+v, %v", empty, err)
	}
}

func TestUpdateObservationMissingIsErrNoRows(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.UpdateObservation(context.Background(), 999, "t", "c"); !errors.Is(err, errObservationNotFound) {
		t.Fatalf("err = %v, want errObservationNotFound", err)
	}
}

func TestDeleteObservationHardRemovesDependents(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "a", Content: "a", Scope: "project"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "b", Content: "b", Scope: "project"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateObservation(ctx, a.ID, "a2", "a2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Judge(ctx, a.ID, b.ID, "related", 1); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteObservation(ctx, a.ID, true); err != nil {
		t.Fatal(err)
	}

	var observations, versions, relations int
	if err := s.DB.QueryRow(`SELECT count(*) FROM observations WHERE id = ?`, a.ID).Scan(&observations); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow(`SELECT count(*) FROM observation_versions WHERE observation_id = ?`, a.ID).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow(`SELECT count(*) FROM memory_relations WHERE source_id = ? OR target_id = ?`, a.ID, a.ID).Scan(&relations); err != nil {
		t.Fatal(err)
	}
	if observations != 0 || versions != 0 || relations != 0 {
		t.Fatalf("hard delete left observations=%d versions=%d relations=%d", observations, versions, relations)
	}
	if _, err := s.GetObservation(ctx, b.ID); err != nil {
		t.Fatalf("hard delete must not touch other observations: %v", err)
	}
}

func TestDeleteObservationSoftKeepsRowAndDependents(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "a", Content: "a", Scope: "project"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateObservation(ctx, a.ID, "a2", "a2"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteObservation(ctx, a.ID, false); err != nil {
		t.Fatal(err)
	}
	var deleted string
	var versions int
	if err := s.DB.QueryRow(`SELECT deleted_at FROM observations WHERE id = ?`, a.ID).Scan(&deleted); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow(`SELECT count(*) FROM observation_versions WHERE observation_id = ?`, a.ID).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if deleted == "" || versions != 1 {
		t.Fatalf("soft delete: deleted_at=%q versions=%d", deleted, versions)
	}
	if _, err := s.UpdateObservation(ctx, a.ID, "a3", "a3"); !errors.Is(err, errObservationNotFound) {
		t.Fatalf("update after soft delete: %v", err)
	}
}

func TestSetPinnedUpdatesPinnedFlag(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "a", Content: "a", Scope: "project"})
	if err != nil {
		t.Fatal(err)
	}

	check := func(want int) {
		t.Helper()
		var got int
		if err := s.DB.QueryRow(`SELECT pinned FROM observations WHERE id = ?`, a.ID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("pinned = %d, want %d", got, want)
		}
	}

	if err := s.SetPinned(ctx, a.ID, true); err != nil {
		t.Fatal(err)
	}
	check(1)
	if err := s.SetPinned(ctx, a.ID, false); err != nil {
		t.Fatal(err)
	}
	check(0)
	if err := s.SetPinned(ctx, 999, true); !errors.Is(err, errObservationNotFound) {
		t.Fatalf("pin missing: %v", err)
	}
}
