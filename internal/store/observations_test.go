package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

func TestSaveThenDedupe(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	in := SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "N+1", Content: "fixed", Scope: "project"}
	a, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatalf("first save: %v", err)
	}
	b, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatalf("second save: %v", err)
	}
	if a.Action != "created" || b.Action != "deduped" {
		t.Fatalf("%s %s", a.Action, b.Action)
	}
	if a.ID != b.ID {
		t.Fatal("dedupe must reuse the row")
	}
	var dc int
	if err := s.DB.QueryRow(`SELECT duplicate_count FROM observations WHERE id=?`, a.ID).Scan(&dc); err != nil {
		t.Fatal(err)
	}
	if dc != 2 {
		t.Fatalf("duplicate_count=%d", dc)
	}
	if b.DuplicateCount != 2 || b.RevisionCount != 1 {
		t.Fatalf("result counts: %+v", b)
	}
}

func TestSaveDedupesOnlyWithinWindow(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	in := SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "old", Content: "c", Scope: "project"}
	a, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	// Push the row outside the rolling window: the same observation must then
	// be stored as a new row instead of being deduped into the old one.
	if _, err := s.DB.Exec(`UPDATE observations SET last_seen_at = datetime('now', ?) WHERE id = ?`, fmt.Sprintf("-%d seconds", int((2*dedupeWindow).Seconds())), a.ID); err != nil {
		t.Fatal(err)
	}
	b, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if b.Action != "created" {
		t.Fatalf("outside the window: action = %q, want created", b.Action)
	}
	if b.ID == a.ID {
		t.Fatal("outside the window must insert a new row")
	}
}

func TestSaveDedupeKeyIncludesProjectAndScope(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "t", Content: "c", Scope: "project"}
	if _, err := s.SaveObservation(ctx, base); err != nil {
		t.Fatal(err)
	}

	other := base
	other.Project = "y"
	if r, err := s.SaveObservation(ctx, other); err != nil || r.Action != "created" {
		t.Fatalf("other project: %+v %v", r, err)
	}

	global := base
	global.Scope = "global"
	if r, err := s.SaveObservation(ctx, global); err != nil || r.Action != "created" {
		t.Fatalf("other scope: %+v %v", r, err)
	}
}

func TestSaveIgnoresSoftDeletedDuplicate(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	in := SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "gone", Content: "c", Scope: "project"}
	a, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE observations SET deleted_at = datetime('now') WHERE id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	b, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if b.Action != "created" || b.ID == a.ID {
		t.Fatalf("soft-deleted row must not absorb the save: %+v", b)
	}
}

func TestSavePersistsObservationFields(t *testing.T) {
	s := openTestStore(t)
	r, err := s.SaveObservation(context.Background(), SaveInput{
		SessionID: "manual-save-x", Project: "x", Type: "decision", Title: "Pick SQLite", Content: "because", Scope: "global",
	})
	if err != nil {
		t.Fatal(err)
	}
	var session, project, typ, title, content, scope, hash string
	var topicNull bool
	if err := s.DB.QueryRow(
		`SELECT session_id, project, type, title, content, scope, normalized_hash, topic_key IS NULL FROM observations WHERE id = ?`, r.ID,
	).Scan(&session, &project, &typ, &title, &content, &scope, &hash, &topicNull); err != nil {
		t.Fatal(err)
	}
	if session != "manual-save-x" || project != "x" || typ != "decision" || title != "Pick SQLite" || content != "because" || scope != "global" {
		t.Fatalf("stored fields: %q %q %q %q %q %q", session, project, typ, title, content, scope)
	}
	if hash != NormalizedHash("decision", "Pick SQLite", "because") {
		t.Fatalf("normalized_hash = %q", hash)
	}
	if !topicNull {
		t.Fatal("topic_key must be NULL for a non-topic save")
	}
}

func TestNormalizedHash(t *testing.T) {
	if got, want := NormalizedHash("BugFix", "N+1", "  fixed \n now "), NormalizedHash("bugfix", "n+1", "fixed now"); got != want {
		t.Fatalf("case and whitespace must not change the hash: %q != %q", got, want)
	}
	if NormalizedHash("bugfix", "t", "c") == NormalizedHash("decision", "t", "c") {
		t.Fatal("type must change the hash")
	}
	if NormalizedHash("bugfix", "t", "c") == NormalizedHash("bugfix", "t", "c2") {
		t.Fatal("content must change the hash")
	}
}

// TestConcurrentSavesAcrossStoresDedupe simulates the CLI and the server (two
// independent Stores, each with its own connection) saving the same
// observation at once while a third connection holds the write lock. A
// deferred transaction would read "no row" in both connections before either
// writes, so the second save would either fail with SQLITE_BUSY or insert a
// duplicate; an IMMEDIATE transaction queues the second save behind the first,
// so it dedupes instead.
func TestConcurrentSavesAcrossStoresDedupe(t *testing.T) {
	cfg := testConfig(t)
	ctx := context.Background()
	a, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	blocker, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()

	// Hold the write lock while both saves start.
	tx, err := blocker.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO sessions(id) VALUES('blocker')`); err != nil {
		t.Fatal(err)
	}

	in := SaveInput{SessionID: "manual-save-x", Project: "x", Type: "bugfix", Title: "race", Content: "c", Scope: "project"}
	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, s := range []*Store{a, b} {
		go func(s *Store) {
			<-start
			_, err := s.SaveObservation(ctx, in)
			errs <- err
		}(s)
	}
	close(start)
	// Both saves are blocked on the write lock by now; release it.
	time.Sleep(250 * time.Millisecond)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent save: %v", err)
		}
	}

	var rows, duplicates int
	if err := a.DB.QueryRow(
		`SELECT count(*), COALESCE(max(duplicate_count), 0) FROM observations WHERE title = 'race' AND deleted_at IS NULL`,
	).Scan(&rows, &duplicates); err != nil {
		t.Fatal(err)
	}
	if rows != 1 || duplicates != 2 {
		t.Fatalf("rows=%d duplicate_count=%d, want 1 row with duplicate_count 2", rows, duplicates)
	}
}

// TestSaveTransactionIsImmediate checks the property that removes the
// check-then-insert race across processes: the transaction SaveObservation
// opens already holds the write lock, so a second writer queues on BEGIN
// instead of reading stale data and failing (or duplicating) on the upgrade.
func TestSaveTransactionIsImmediate(t *testing.T) {
	s := openTestStore(t)
	other, err := Open(s.Cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	// Fail immediately instead of waiting, so the check is deterministic.
	if _, err := other.DB.Exec(`PRAGMA busy_timeout=0`); err != nil {
		t.Fatal(err)
	}

	tx, err := s.DB.Begin() // the same begin SaveObservation uses
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	if _, err := other.DB.Exec(`BEGIN IMMEDIATE`); err == nil {
		other.DB.Exec(`ROLLBACK`)
		t.Fatal("a second connection acquired the write lock: the save transaction is deferred, not immediate")
	}
}

// reviewAfterIsMonthsAhead reports whether id's review_after sits about months
// months in the future. The comparison happens in SQLite with a two-minute
// tolerance so the test cannot flake on a clock tick.
func reviewAfterIsMonthsAhead(t *testing.T, s *Store, id int64, months int) bool {
	t.Helper()
	var ok int
	if err := s.DB.QueryRow(
		`SELECT review_after IS NOT NULL AND abs(julianday(review_after) - julianday('now', ?)) < 0.002
		 FROM observations WHERE id = ?`,
		fmt.Sprintf("+%d months", months), id,
	).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok == 1
}

// TestSaveAssignsReviewAfterByType pins the review policy: volatile types
// expire in 3 months, working knowledge in 6, durable knowledge in 12, and
// anything else never expires.
func TestSaveAssignsReviewAfterByType(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	for _, tc := range []struct {
		typ    string
		months int
	}{
		{"config", 3}, {"preference", 3},
		{"discovery", 6}, {"pattern", 6}, {"decision", 6},
		{"architecture", 12}, {"bugfix", 12}, {"policy", 12},
	} {
		res, err := s.SaveObservation(ctx, SaveInput{
			SessionID: "manual-save-x", Project: "x", Type: tc.typ,
			Title: tc.typ, Content: "content of " + tc.typ, Scope: "project",
		})
		if err != nil {
			t.Fatalf("%s: %v", tc.typ, err)
		}
		if !reviewAfterIsMonthsAhead(t, s, res.ID, tc.months) {
			t.Errorf("%s: review_after is not %d months ahead", tc.typ, tc.months)
		}
	}

	res, err := s.SaveObservation(ctx, SaveInput{
		SessionID: "manual-save-x", Project: "x", Type: "note", Title: "n", Content: "c", Scope: "project",
	})
	if err != nil {
		t.Fatal(err)
	}
	var reviewAfter sql.NullString
	if err := s.DB.QueryRow(`SELECT review_after FROM observations WHERE id = ?`, res.ID).Scan(&reviewAfter); err != nil {
		t.Fatal(err)
	}
	if reviewAfter.Valid {
		t.Errorf("note: review_after = %q, want NULL", reviewAfter.String)
	}
}

// TestConfigObservationNeedsReviewAfterItsDate checks a saved config memory is
// active before its date and needs_review once review_after has passed, as the
// read path reports it.
func TestConfigObservationNeedsReviewAfterItsDate(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	res, err := s.SaveObservation(ctx, SaveInput{
		SessionID: "manual-save-x", Project: "x", Type: "config",
		Title: "rotating key", Content: "the key rotates quarterly", Scope: "project",
	})
	if err != nil {
		t.Fatal(err)
	}

	hits, err := s.Context(ctx, "x", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].State != "active" {
		t.Fatalf("before its date: %+v, want one active hit", hits)
	}

	if _, err := s.DB.Exec(`UPDATE observations SET review_after = datetime('now', '-1 day') WHERE id = ?`, res.ID); err != nil {
		t.Fatal(err)
	}
	hits, err = s.Context(ctx, "x", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].State != "needs_review" {
		t.Fatalf("after its date: %+v, want one needs_review hit", hits)
	}
}

// TestTopicUpdateKeepsExplicitReviewAfter checks an update of a topic row does
// not overwrite a review_after that was set deliberately.
func TestTopicUpdateKeepsExplicitReviewAfter(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	in := SaveInput{
		SessionID: "manual-save-x", Project: "x", Type: "config",
		Title: "first", Content: "first content", Scope: "project", TopicKey: "architecture/auth",
	}
	res, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	const explicit = "2030-01-01 00:00:00"
	if _, err := s.DB.Exec(`UPDATE observations SET review_after = ? WHERE id = ?`, explicit, res.ID); err != nil {
		t.Fatal(err)
	}

	in.Title, in.Content = "second", "second content"
	updated, err := s.SaveObservation(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != res.ID || updated.Action != "updated" {
		t.Fatalf("topic update = %+v, want an update of row %d", updated, res.ID)
	}
	var got sql.NullString
	if err := s.DB.QueryRow(`SELECT review_after FROM observations WHERE id = ?`, res.ID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got.String != explicit {
		t.Fatalf("review_after = %q, want the explicit %q", got.String, explicit)
	}
}
