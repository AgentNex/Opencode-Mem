package store

import (
	"context"
	"fmt"
)

// contextDefaultBudget caps how many observations Context returns when the
// caller does not ask for a smaller or larger window.
const contextDefaultBudget = 20

// Context returns the observations worth putting in front of an agent right
// now: every pinned memory, then the most recently updated unpinned ones, capped
// at budget rows (20 when budget is not positive). Pinned rows are never
// dropped by the budget, even when there are more of them than it allows.
// Visibility is the default one: the project's own rows plus global rows, never
// personal ones; with an empty project only global rows are visible. Each hit
// carries its review State derived from review_after.
func (s *Store) Context(ctx context.Context, project string, budget int) ([]SearchHit, error) {
	if budget <= 0 {
		budget = contextDefaultBudget
	}

	where := `deleted_at IS NULL AND scope IN ('project', 'global')`
	var args []any
	if project != "" {
		where += ` AND (project = ? OR scope = 'global')`
		args = append(args, project)
	} else {
		// Without a project there is no per-project view to show, so only
		// globally scoped memories are visible: never another project's rows.
		where += ` AND scope = 'global'`
	}

	hits, err := s.contextRows(ctx, where+` AND pinned = 1 ORDER BY updated_at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	if remaining := budget - len(hits); remaining > 0 {
		unpinned, err := s.contextRows(ctx,
			where+` AND pinned = 0 ORDER BY updated_at DESC, id DESC LIMIT ?`,
			append(args, remaining)...)
		if err != nil {
			return nil, err
		}
		hits = append(hits, unpinned...)
	}
	return hits, nil
}

// contextRows runs one context query over where and scans its hits.
func (s *Store) contextRows(ctx context.Context, where string, args ...any) ([]SearchHit, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, type, title, substr(content, 1, 160), COALESCE(project, ''), scope,
		        COALESCE(topic_key, ''), `+stateExpr+`,
		        COALESCE(created_at, ''), COALESCE(updated_at, ''), pinned
		 FROM observations
		 WHERE `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("context: %w", err)
	}
	defer rows.Close()

	hits := make([]SearchHit, 0)
	for rows.Next() {
		var h SearchHit
		if err := rows.Scan(&h.ID, &h.Type, &h.Title, &h.Snippet, &h.Project, &h.Scope,
			&h.TopicKey, &h.State, &h.CreatedAt, &h.UpdatedAt, &h.Pinned); err != nil {
			return nil, fmt.Errorf("context: scan: %w", err)
		}
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("context: %w", err)
	}
	return hits, nil
}
