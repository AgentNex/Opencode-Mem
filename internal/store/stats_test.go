package store

import (
	"context"
	"strings"
	"testing"
)

func TestDoctorReportsHealthyFreshDB(t *testing.T) {
	s := openTestStore(t)
	r, err := s.Doctor(context.Background())
	if err != nil || !r.OK || !r.FTSOK {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestDoctorReportsDetailsOfHealthyDB(t *testing.T) {
	s := openTestStore(t)
	r, err := s.Doctor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK {
		t.Fatalf("OK = false, problems: %v", r.Problems)
	}
	if !r.FTSOK {
		t.Fatal("FTSOK = false")
	}
	if r.Integrity != "ok" {
		t.Fatalf("Integrity = %q, want ok", r.Integrity)
	}
	if r.SchemaVersion != SchemaVersion {
		t.Fatalf("SchemaVersion = %d, want %d", r.SchemaVersion, SchemaVersion)
	}
	if len(r.Problems) != 0 {
		t.Fatalf("Problems = %v, want none", r.Problems)
	}
}

func TestDoctorFlagsOrphanedVersions(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.DB.Exec(`INSERT INTO observation_versions(observation_id, title, content, version) VALUES(999, 't', 'c', 1)`); err != nil {
		t.Fatal(err)
	}
	r, err := s.Doctor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.OK {
		t.Fatal("OK = true with an orphaned version")
	}
	if !r.FTSOK {
		t.Fatal("FTSOK should stay true")
	}
	if len(r.Problems) == 0 {
		t.Fatal("expected a problem describing the orphaned version")
	}
	found := false
	for _, p := range r.Problems {
		if strings.Contains(p, "version") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Problems = %v, want one mentioning versions", r.Problems)
	}
}

// insertStatObservation inserts an observation directly (the save API is a later
// task) and applies an optional extra column assignment.
func insertStatObservation(t *testing.T, s *Store, project, scope, typ, extra string) {
	t.Helper()
	res, err := s.DB.Exec(
		`INSERT INTO observations(session_id, type, title, content, project, scope)
		 VALUES('manual-save-x', ?, 'title', 'content', ?, ?)`,
		typ, project, scope,
	)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if extra != "" {
		if _, err := s.DB.Exec(`UPDATE observations SET `+extra+` WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}
}

// seedStatsData fills a store with a known mix of live, deleted, pinned,
// review-due, personal and global observations across two projects.
func seedStatsData(t *testing.T, s *Store) {
	t.Helper()
	insertStatObservation(t, s, "alpha", "project", "bugfix", "pinned = 1")                              // 1 live pinned
	insertStatObservation(t, s, "alpha", "project", "discovery", "")                                     // 2 live
	insertStatObservation(t, s, "alpha", "personal", "decision", "")                                     // 3 live personal
	insertStatObservation(t, s, "beta", "global", "pattern", "")                                         // 4 live global
	insertStatObservation(t, s, "beta", "project", "pattern", "")                                        // 5 live
	insertStatObservation(t, s, "alpha", "project", "bugfix", "deleted_at = datetime('now')")            // 6 deleted
	insertStatObservation(t, s, "alpha", "project", "bugfix", "review_after = datetime('now','-1 day')") // 7 live, review due
}

func TestStatsCountsEverythingWhenNoProjectGiven(t *testing.T) {
	s := openTestStore(t)
	seedStatsData(t, s)
	st, err := s.Stats(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if st.Total != 7 || st.Live != 6 || st.Deleted != 1 {
		t.Fatalf("total/live/deleted = %d/%d/%d, want 7/6/1", st.Total, st.Live, st.Deleted)
	}
	if st.Pinned != 1 {
		t.Fatalf("Pinned = %d, want 1", st.Pinned)
	}
	if st.NeedsReview != 1 {
		t.Fatalf("NeedsReview = %d, want 1", st.NeedsReview)
	}
	wantType := map[string]int{"bugfix": 2, "discovery": 1, "decision": 1, "pattern": 2}
	for k, v := range wantType {
		if st.ByType[k] != v {
			t.Errorf("ByType[%q] = %d, want %d (all: %v)", k, st.ByType[k], v, st.ByType)
		}
	}
	if len(st.ByType) != len(wantType) {
		t.Errorf("ByType = %v, want %v", st.ByType, wantType)
	}
	wantScope := map[string]int{"project": 4, "personal": 1, "global": 1}
	if len(st.ByScope) != len(wantScope) {
		t.Fatalf("ByScope = %v, want %v", st.ByScope, wantScope)
	}
	for k, v := range wantScope {
		if st.ByScope[k] != v {
			t.Errorf("ByScope[%q] = %d, want %d", k, st.ByScope[k], v)
		}
	}
	wantProjects := map[string]int{"alpha": 4, "beta": 2}
	if len(st.Projects) != len(wantProjects) {
		t.Fatalf("Projects = %v, want %v", st.Projects, wantProjects)
	}
	for _, p := range st.Projects {
		if wantProjects[p.Project] != p.Count {
			t.Errorf("Projects[%q] = %d, want %d", p.Project, p.Count, wantProjects[p.Project])
		}
	}
	// Highest count first.
	if st.Projects[0].Project != "alpha" {
		t.Errorf("Projects not ordered by count: %v", st.Projects)
	}
}

func TestStatsProjectFilterUsesProjectAndGlobalVisibility(t *testing.T) {
	s := openTestStore(t)
	seedStatsData(t, s)
	st, err := s.Stats(context.Background(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	// alpha rows (1,2,3,6,7) plus the global beta row (4); personal row 3 is
	// excluded by default visibility, beta's project row 5 is not visible.
	if st.Total != 5 || st.Live != 4 || st.Deleted != 1 {
		t.Fatalf("total/live/deleted = %d/%d/%d, want 5/4/1", st.Total, st.Live, st.Deleted)
	}
	if st.Pinned != 1 || st.NeedsReview != 1 {
		t.Fatalf("pinned/needsReview = %d/%d, want 1/1", st.Pinned, st.NeedsReview)
	}
	if st.ByScope["personal"] != 0 {
		t.Errorf("ByScope includes personal: %v", st.ByScope)
	}
	if st.ByScope["project"] != 3 || st.ByScope["global"] != 1 {
		t.Errorf("ByScope = %v, want project 3 and global 1", st.ByScope)
	}
	if st.ByType["pattern"] != 1 {
		t.Errorf("ByType = %v, want pattern 1 (the global row)", st.ByType)
	}
	// The project list is always the full overview, independent of the filter.
	if len(st.Projects) != 2 {
		t.Errorf("Projects = %v, want both projects", st.Projects)
	}
}

func TestStatsNeedsReviewNormalizesTimestampFormats(t *testing.T) {
	s := openTestStore(t)
	var today string
	if err := s.DB.QueryRow(`SELECT strftime('%Y-%m-%d', 'now')`).Scan(&today); err != nil {
		t.Fatal(err)
	}
	// Same date as now but in RFC3339: the 'T' sorts after the space of the
	// canonical form, so a plain TEXT comparison would miss these even though
	// they are in the past.
	insertStatObservation(t, s, "alpha", "project", "bugfix", "review_after = '"+today+"T00:00:00Z'")
	insertStatObservation(t, s, "alpha", "project", "bugfix", "review_after = '"+today+"T00:00:00+02:00'")
	st, err := s.Stats(context.Background(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if st.NeedsReview != 2 {
		t.Fatalf("NeedsReview = %d, want 2 for non-canonical review_after values", st.NeedsReview)
	}
}

func TestStatsEmptyStoreReturnsEmptyNonNilMaps(t *testing.T) {
	s := openTestStore(t)
	st, err := s.Stats(context.Background(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if st.Total != 0 || len(st.Projects) != 0 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if st.ByType == nil || st.ByScope == nil {
		t.Fatalf("maps must be non-nil: %+v", st)
	}
}
