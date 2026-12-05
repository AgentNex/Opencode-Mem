package store

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// SearchQuery is one observation search: free text plus the filters that
// narrow it. Limit and Offset page the ranked hits; AllScopes widens
// visibility from the default project+global to every scope (including
// personal).
type SearchQuery struct {
	Text      string
	Project   string
	Type      string
	Scope     string
	Limit     int
	Offset    int
	AllScopes bool
}

// SearchHit is one observation in a search result. Snippet is the highlighted
// excerpt, Rank the FTS relevance (0 for the LIKE fallback) and State the
// review status derived from review_after ("active" or "needs_review").
type SearchHit struct {
	ID        int64
	Type      string
	Title     string
	Snippet   string
	Project   string
	Scope     string
	TopicKey  string
	State     string
	Rank      float64
	CreatedAt string
	UpdatedAt string
}

const (
	searchDefaultLimit = 20
	searchMaxLimit     = 200
)

// SearchObservations finds live observations matching q, ranked by relevance.
// It returns the page of hits and the total number of matches before
// pagination. Queries of three or more runes go through the trigram FTS index;
// shorter ones fall back to a substring LIKE. Visibility defaults to the
// project's own rows plus global ones; personal rows appear only with
// AllScopes.
func (s *Store) SearchObservations(ctx context.Context, q SearchQuery) ([]SearchHit, int, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = searchDefaultLimit
	}
	if limit > searchMaxLimit {
		limit = searchMaxLimit
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	text := strings.TrimSpace(q.Text)

	var from strings.Builder
	var where []string
	var args []any

	from.WriteString(` FROM observations o`)

	useFTS := utf8.RuneCountInString(text) >= 3
	switch {
	case useFTS:
		from.WriteString(` JOIN observations_fts ON observations_fts.rowid = o.id`)
		where = append(where, `observations_fts MATCH ?`)
		args = append(args, ftsMatch(text))
	case text != "":
		where = append(where, `(o.title LIKE ? ESCAPE '\' OR o.content LIKE ? ESCAPE '\')`)
		pattern := "%" + escapeLike(text) + "%"
		args = append(args, pattern, pattern)
	}

	where = append(where, `o.deleted_at IS NULL`)

	if q.Project != "" {
		where = append(where, `(o.project = ? OR o.scope = 'global')`)
		args = append(args, q.Project)
	}
	if q.Type != "" {
		where = append(where, `o.type = ?`)
		args = append(args, q.Type)
	}
	if q.Scope != "" {
		where = append(where, `o.scope = ?`)
		args = append(args, q.Scope)
	}
	if !q.AllScopes {
		where = append(where, `o.scope IN ('project', 'global')`)
	}

	whereSQL := " WHERE " + strings.Join(where, " AND ")

	var total int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*)`+from.String()+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("search observations: count: %w", err)
	}

	snippetExpr, rankExpr, orderSQL := `substr(o.content, 1, 160)`, `0.0`, `o.pinned DESC, o.updated_at DESC`
	if useFTS {
		snippetExpr = `snippet(observations_fts, 1, '', '', '…', 12)`
		rankExpr = `bm25(observations_fts)`
		orderSQL = `rank ASC, o.pinned DESC, o.updated_at DESC`
	}

	query := `SELECT o.id, o.type, o.title, ` + snippetExpr + `, ` +
		`COALESCE(o.project, ''), o.scope, COALESCE(o.topic_key, ''), ` +
		`CASE WHEN o.review_after IS NOT NULL AND o.review_after <= datetime('now') THEN 'needs_review' ELSE 'active' END, ` +
		rankExpr + `, COALESCE(o.created_at, ''), COALESCE(o.updated_at, '')` +
		from.String() + whereSQL +
		` ORDER BY ` + orderSQL + ` LIMIT ? OFFSET ?`
	rowArgs := append(append([]any{}, args...), limit, offset)

	rows, err := s.DB.QueryContext(ctx, query, rowArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("search observations: %w", err)
	}
	defer rows.Close()

	hits := make([]SearchHit, 0, limit)
	for rows.Next() {
		var h SearchHit
		if err := rows.Scan(&h.ID, &h.Type, &h.Title, &h.Snippet, &h.Project, &h.Scope, &h.TopicKey, &h.State, &h.Rank, &h.CreatedAt, &h.UpdatedAt); err != nil {
			return nil, 0, fmt.Errorf("search observations: scan: %w", err)
		}
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("search observations: %w", err)
	}
	return hits, total, nil
}
