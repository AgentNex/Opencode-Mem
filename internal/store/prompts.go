package store

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Prompt is a user prompt captured from a session.
type Prompt struct {
	ID        int64
	SessionID string
	Project   string
	Content   string
	CreatedAt string
}

// SavePrompt stores a user prompt, creating its session first if needed, and
// returns the new prompt id. The insert and its journal entry share a
// transaction.
func (s *Store) SavePrompt(ctx context.Context, sessionID, project, content string) (int64, error) {
	if _, err := s.EnsureSession(ctx, sessionID, project, ""); err != nil {
		return 0, err
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("save prompt: begin: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`INSERT INTO user_prompts(session_id, content, project, created_at, sync_id) VALUES(?, ?, ?, datetime('now'), ?)`,
		sessionID, content, project, NewSyncID(),
	)
	if err != nil {
		return 0, fmt.Errorf("save prompt: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("save prompt: %w", err)
	}
	key, payload, err := loadPromptMutation(ctx, tx, id)
	if err != nil {
		return 0, err
	}
	if err := s.enqueueMutation(ctx, tx, "prompt", key, "upsert", payload); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("save prompt: commit: %w", err)
	}
	return id, nil
}

// SearchPrompts returns prompts matching text, newest first. Results are
// limited to the given project plus global rows (NULL project); an empty
// project searches everything. Queries of three or more runes use the trigram
// FTS index, shorter ones fall back to LIKE, and an empty query lists the most
// recent prompts.
func (s *Store) SearchPrompts(ctx context.Context, text, project string, limit int) ([]Prompt, error) {
	if limit <= 0 {
		limit = 20
	}
	query := strings.TrimSpace(text)

	var sb strings.Builder
	var args []any
	hasWhere := false
	sb.WriteString(`SELECT p.id, COALESCE(p.session_id, ''), COALESCE(p.project, ''), COALESCE(p.content, ''), COALESCE(p.created_at, '') FROM user_prompts p`)

	switch {
	case query == "":
		// No query: list recent prompts.
	case utf8.RuneCountInString(query) >= 3:
		sb.WriteString(` JOIN prompts_fts ON prompts_fts.rowid = p.id WHERE prompts_fts MATCH ?`)
		args = append(args, ftsMatch(query))
		hasWhere = true
	default:
		sb.WriteString(` WHERE p.content LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(query)+"%")
		hasWhere = true
	}

	if project != "" {
		if hasWhere {
			sb.WriteString(` AND`)
		} else {
			sb.WriteString(` WHERE`)
		}
		sb.WriteString(` (p.project = ? OR p.project IS NULL)`)
		args = append(args, project)
	}

	sb.WriteString(` ORDER BY p.id DESC LIMIT ?`)
	args = append(args, limit)

	rows, err := s.DB.QueryContext(ctx, sb.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("search prompts: %w", err)
	}
	defer rows.Close()

	var out []Prompt
	for rows.Next() {
		var p Prompt
		if err := rows.Scan(&p.ID, &p.SessionID, &p.Project, &p.Content, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("search prompts: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search prompts: %w", err)
	}
	return out, nil
}

// ftsMatch turns free text into a safe FTS5 expression: every whitespace
// separated term is quoted as a phrase, and terms are ANDed together.
func ftsMatch(query string) string {
	terms := strings.Fields(query)
	for i, term := range terms {
		terms[i] = `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
	}
	return strings.Join(terms, " ")
}

// escapeLike escapes the LIKE wildcards so user text matches literally. It is
// meant to be used with ESCAPE '\'.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
