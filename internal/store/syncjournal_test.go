package store

import (
	"context"
	"encoding/json"
	"testing"
)

func TestSaveEnqueuesMutation(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"})
	m, _ := s.PendingMutations(ctx, 10)
	if len(m) != 1 || m[0].Entity != "observation" || m[0].Op != "upsert" {
		t.Fatalf("%+v", m)
	}
}

// syncMutationOps returns the entity/op pairs of every pending mutation, in
// journal order.
func syncMutationOps(t *testing.T, s *Store) [][2]string {
	t.Helper()
	ms, err := s.PendingMutations(context.Background(), 100)
	if err != nil {
		t.Fatalf("PendingMutations: %v", err)
	}
	ops := make([][2]string, len(ms))
	for i, m := range ms {
		ops[i] = [2]string{m.Entity, m.Op}
	}
	return ops
}

func TestMutationJournalCoversEveryWritePath(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	res, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateObservation(ctx, res.ID, "t2", "c2"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPinned(ctx, res.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteObservation(ctx, res.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SavePrompt(ctx, "manual-save-x", "x", "a prompt"); err != nil {
		t.Fatal(err)
	}

	want := [][2]string{
		{"observation", "upsert"},
		{"observation", "upsert"},
		{"observation", "upsert"},
		{"observation", "delete"},
		{"prompt", "upsert"},
	}
	got := syncMutationOps(t, s)
	if len(got) != len(want) {
		t.Fatalf("got %d mutations %v, want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("mutation %d = %v, want %v (all: %v)", i, got[i], want[i], got)
		}
	}

	var tombstones int
	if err := s.DB.QueryRow(`SELECT count(*) FROM sync_delete_tombstones WHERE entity = 'observation'`).Scan(&tombstones); err != nil {
		t.Fatal(err)
	}
	if tombstones != 1 {
		t.Fatalf("got %d observation tombstones, want 1", tombstones)
	}
}

func TestMutationPayloadsAreJSONWithStableEntityKeys(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SavePrompt(ctx, "manual-save-x", "x", "a prompt"); err != nil {
		t.Fatal(err)
	}

	ms, err := s.PendingMutations(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 {
		t.Fatalf("got %d mutations, want 2", len(ms))
	}
	for _, m := range ms {
		if m.EntityKey == "" {
			t.Fatalf("empty entity key: %+v", m)
		}
		if m.OccurredAt == "" {
			t.Fatalf("empty occurred_at: %+v", m)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(m.Payload), &payload); err != nil {
			t.Fatalf("payload is not JSON: %v (%q)", err, m.Payload)
		}
		if payload["sync_id"] != m.EntityKey {
			t.Fatalf("payload sync_id %v != entity key %q", payload["sync_id"], m.EntityKey)
		}
	}
}

func TestAckMutationsRemovesThemFromPending(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	for _, title := range []string{"one", "two"} {
		if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: title, Content: "c", Scope: "project"}); err != nil {
			t.Fatal(err)
		}
	}

	ms, err := s.PendingMutations(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 {
		t.Fatalf("got %d pending, want 2", len(ms))
	}
	if err := s.AckMutations(ctx, []int64{ms[0].Seq}); err != nil {
		t.Fatal(err)
	}
	rest, err := s.PendingMutations(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 1 || rest[0].Seq != ms[1].Seq {
		t.Fatalf("after ack got %+v, want only seq %d", rest, ms[1].Seq)
	}
}

func TestPendingMutationsHonoursLimit(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	for _, title := range []string{"one", "two", "three"} {
		if _, err := s.SaveObservation(ctx, SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: title, Content: "c", Scope: "project"}); err != nil {
			t.Fatal(err)
		}
	}
	ms, err := s.PendingMutations(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 {
		t.Fatalf("got %d mutations, want 2", len(ms))
	}
	if ms[0].Seq >= ms[1].Seq {
		t.Fatalf("mutations are not in seq order: %+v", ms)
	}
}

func TestNewSyncIDIsUniqueUUID(t *testing.T) {
	a, b := NewSyncID(), NewSyncID()
	if a == b {
		t.Fatalf("duplicate sync id %q", a)
	}
	if len(a) != 36 || a[8] != '-' || a[13] != '-' || a[18] != '-' || a[23] != '-' {
		t.Fatalf("not a UUID: %q", a)
	}
}
