package store

import (
	"context"
	"database/sql"
	"fmt"
)

// Relation is one row of memory_relations: a judgment the agent made about how
// two memories relate.
type Relation struct {
	ID             int64
	SourceID       int64
	TargetID       int64
	Relation       string
	Confidence     float64
	JudgmentStatus string
	CreatedAt      string
}

// validRelation reports whether r is one of the judgment relations v1 knows
// about.
func validRelation(r string) bool {
	switch r {
	case "related", "compatible", "scoped", "supersedes", "conflicts_with", "not_conflict":
		return true
	}
	return false
}

// Judge persists a verdict the agent already reached as a resolved relation
// and returns the new row id. Opencode-Mem makes no model call here.
func (s *Store) Judge(ctx context.Context, source, target int64, relation string, confidence float64) (int64, error) {
	if !validRelation(relation) {
		return 0, fmt.Errorf("judge: unknown relation %q", relation)
	}
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO memory_relations(source_id, target_id, relation, confidence, judgment_status, created_at)
		 VALUES(?, ?, ?, ?, 'resolved', datetime('now'))`,
		source, target, relation, confidence,
	)
	if err != nil {
		return 0, fmt.Errorf("judge %d %s %d: %w", source, relation, target, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("judge %d %s %d: %w", source, relation, target, err)
	}
	return id, nil
}

// Relations returns every relation whose source or target is observationID,
// oldest first.
func (s *Store) Relations(ctx context.Context, observationID int64) ([]Relation, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, source_id, target_id, relation, confidence, judgment_status, created_at
		 FROM memory_relations WHERE source_id = ? OR target_id = ? ORDER BY id`,
		observationID, observationID,
	)
	if err != nil {
		return nil, fmt.Errorf("relations for %d: %w", observationID, err)
	}
	defer rows.Close()

	rels := []Relation{}
	for rows.Next() {
		var r Relation
		var createdAt sql.NullString
		if err := rows.Scan(&r.ID, &r.SourceID, &r.TargetID, &r.Relation, &r.Confidence, &r.JudgmentStatus, &createdAt); err != nil {
			return nil, fmt.Errorf("relations for %d: %w", observationID, err)
		}
		r.CreatedAt = createdAt.String
		rels = append(rels, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("relations for %d: %w", observationID, err)
	}
	return rels, nil
}
