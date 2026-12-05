package store

import (
	"context"
	"fmt"
)

// ProjectCount is one project and how many live observations it holds.
type ProjectCount struct {
	Project string
	Count   int
}

// Stats is an overview of the observations in the database.
type Stats struct {
	Total       int
	Live        int
	Deleted     int
	Pinned      int
	NeedsReview int
	ByType      map[string]int
	ByScope     map[string]int
	Projects    []ProjectCount
}

// Stats aggregates observation counts. With an empty project every row is
// counted; with a project the counts are limited to rows visible to it
// (project + global, never personal). Projects is always the full list.
func (s *Store) Stats(ctx context.Context, project string) (Stats, error) {
	st := Stats{ByType: map[string]int{}, ByScope: map[string]int{}, Projects: []ProjectCount{}}

	// visible restricts a query to the rows a project may see.
	visible := ""
	var args []any
	if project != "" {
		visible = ` AND (scope = 'global' OR (project = ? AND scope <> 'personal'))`
		args = []any{project}
	}

	counts := []struct {
		cond string
		dst  *int
	}{
		{"", &st.Total},
		{" AND deleted_at IS NULL", &st.Live},
		{" AND deleted_at IS NOT NULL", &st.Deleted},
		{" AND deleted_at IS NULL AND pinned = 1", &st.Pinned},
		{" AND deleted_at IS NULL AND review_after IS NOT NULL AND datetime(review_after) <= datetime('now')", &st.NeedsReview},
	}
	for _, c := range counts {
		q := `SELECT count(*) FROM observations WHERE 1=1` + visible + c.cond
		if err := s.DB.QueryRowContext(ctx, q, args...).Scan(c.dst); err != nil {
			return Stats{}, fmt.Errorf("stats count: %w", err)
		}
	}

	group := func(column string, dst map[string]int) error {
		q := `SELECT ` + column + `, count(*) FROM observations
		      WHERE deleted_at IS NULL` + visible + ` GROUP BY ` + column
		rows, err := s.DB.QueryContext(ctx, q, args...)
		if err != nil {
			return fmt.Errorf("stats by %s: %w", column, err)
		}
		defer rows.Close()
		for rows.Next() {
			var key string
			var n int
			if err := rows.Scan(&key, &n); err != nil {
				return fmt.Errorf("stats by %s: %w", column, err)
			}
			dst[key] = n
		}
		return rows.Err()
	}
	if err := group("type", st.ByType); err != nil {
		return Stats{}, err
	}
	if err := group("scope", st.ByScope); err != nil {
		return Stats{}, err
	}

	// The project list is an overview of the whole database, not of one
	// project's visible slice, so it ignores the project filter.
	rows, err := s.DB.QueryContext(ctx,
		`SELECT project, count(*) FROM observations
		 WHERE deleted_at IS NULL AND project IS NOT NULL AND project <> ''
		 GROUP BY project ORDER BY count(*) DESC, project`)
	if err != nil {
		return Stats{}, fmt.Errorf("stats projects: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p ProjectCount
		if err := rows.Scan(&p.Project, &p.Count); err != nil {
			return Stats{}, fmt.Errorf("stats projects: %w", err)
		}
		st.Projects = append(st.Projects, p)
	}
	if err := rows.Err(); err != nil {
		return Stats{}, fmt.Errorf("stats projects: %w", err)
	}
	return st, nil
}
