package store

import (
	"context"
	"fmt"
)

// contextDefaultBudget caps how many observations Context returns when the
// caller does not ask for a smaller or larger window.
const contextDefaultBudget = 20

// contextStateExpr computes a hit's state from review_after. Both sides are
// normalized with datetime() so non-canonical timestamps (RFC3339 with a 'T',
// timezone offsets) compare chronologically instead of as raw text.
const contextStateExpr = `CASE WHEN review_after IS NOT NULL AND datetime(review_after) <= datetime('now') THEN 'needs_review' ELSE 'active' END`

// Context returns the observations worth putting in front of an agent right
// now: pinned memories first, then the most recently updated ones, capped at
// budget rows (20 when budget is not positive). Visibility is the default one:
// the project's own rows plus global rows, never personal ones. Each hit carries
// its review State derived from review_after.
func (s *Store) Context(ctx context.Context, project string, budget int) ([]SearchHit, error) {
	if budget <= 0 {
		budget = contextDefaultBudget
	}

	where := `deleted_at IS NULL AND scope IN ('project', 'global')`
	var args []any
	if project != "" {
		where += ` AND (project = ? OR scope = 'global')`
		args = append(args, project)
	}
	args = append(args, budget)

	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, type, title, substr(content, 1, 160), COALESCE(project, ''), scope,
		        COALESCE(topic_key, ''), `+contextStateExpr+`,
		        COALESCE(created_at, ''), COALESCE(updated_at, '')
		 FROM observations
		 WHERE `+where+`
		 ORDER BY pinned DESC, updated_at DESC
		 LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("context: %w", err)
	}
	defer rows.Close()

	hits := make([]SearchHit, 0)
	for rows.Next() {
		var h SearchHit
		if err := rows.Scan(&h.ID, &h.Type, &h.Title, &h.Snippet, &h.Project, &h.Scope,
			&h.TopicKey, &h.State, &h.CreatedAt, &h.UpdatedAt); err != nil {
			return nil, fmt.Errorf("context: scan: %w", err)
		}
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("context: %w", err)
	}
	return hits, nil
}
