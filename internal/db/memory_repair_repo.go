package db

import (
	"context"
	"database/sql"
)

// MemoryRepairRow is one row a curation repair rule matched, with the columns the repair changes
// or records. Fields a rule does not read stay empty.
type MemoryRepairRow struct {
	ID, Category, Key, Value, State, Reason string
}

// MemoryRepairRepository reads the rows the curation repair rules match and writes the repairs and
// their record (memory_repairs). A *sql.Tx is a Querier, so a repair and its record share one
// transaction.
type MemoryRepairRepository struct {
	q Querier
}

// NewMemoryRepairRepository creates a memory repair repository.
func NewMemoryRepairRepository(q Querier) *MemoryRepairRepository {
	return &MemoryRepairRepository{q: q}
}

// RawSemanticCopies returns the active semantic rows written with promotedReason whose value is
// the full content of an episodic row.
func (r *MemoryRepairRepository) RawSemanticCopies(ctx context.Context, promotedReason string) ([]MemoryRepairRow, error) {
	return r.list(ctx, func(rows *sql.Rows, m *MemoryRepairRow) error {
		return rows.Scan(&m.ID, &m.Category, &m.Key, &m.Value, &m.State, &m.Reason)
	}, `SELECT s.id, s.category, s.key, s.value, s.memory_state, COALESCE(s.state_reason, '') FROM semantic_memory s
		 WHERE s.memory_state = 'active' AND s.state_reason = ?
		   AND EXISTS (SELECT 1 FROM episodic_memory e WHERE e.content = s.value)`, promotedReason)
}

// RawReviewCandidates returns the review candidates with status and origin whose value is the full
// content of an episodic row.
func (r *MemoryRepairRepository) RawReviewCandidates(ctx context.Context, status, origin string) ([]MemoryRepairRow, error) {
	return r.list(ctx, func(rows *sql.Rows, m *MemoryRepairRow) error {
		return rows.Scan(&m.ID, &m.Category, &m.Key, &m.Value)
	}, `SELECT q.id, q.category, q.key, q.value FROM memory_review_queue q
		 WHERE q.status = ? AND q.origin = ?
		   AND EXISTS (SELECT 1 FROM episodic_memory e WHERE e.content = q.value)`, status, origin)
}

// PromotedEpisodes returns the episodic rows in state promoted with one of the two reasons.
func (r *MemoryRepairRepository) PromotedEpisodes(ctx context.Context, reasonA, reasonB string) ([]MemoryRepairRow, error) {
	return r.list(ctx, func(rows *sql.Rows, m *MemoryRepairRow) error {
		return rows.Scan(&m.ID, &m.State, &m.Reason)
	}, `SELECT id, memory_state, COALESCE(state_reason, '') FROM episodic_memory
		 WHERE memory_state = 'promoted' AND state_reason IN (?, ?)`, reasonA, reasonB)
}

// MarkSemanticStale sets a semantic row to stale with reason.
func (r *MemoryRepairRepository) MarkSemanticStale(ctx context.Context, id, reason string) error {
	_, err := r.q.ExecContext(ctx, `UPDATE semantic_memory SET memory_state = 'stale', state_reason = ? WHERE id = ?`, reason, id)
	return err
}

// ReactivateEpisode sets an episodic row to active with reason.
func (r *MemoryRepairRepository) ReactivateEpisode(ctx context.Context, id, reason string) error {
	_, err := r.q.ExecContext(ctx, `UPDATE episodic_memory SET memory_state = 'active', state_reason = ? WHERE id = ?`, reason, id)
	return err
}

// Record writes one repair: the rule, the row, the action, and the row's bytes before it as JSON.
func (r *MemoryRepairRepository) Record(ctx context.Context, rule, table, sourceID, action, beforeJSON string) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO memory_repairs (id, rule, source_table, source_id, before_json, action) VALUES (?, ?, ?, ?, ?, ?)`,
		NewID(), rule, table, sourceID, beforeJSON, action)
	return err
}

func (r *MemoryRepairRepository) list(ctx context.Context, scan func(*sql.Rows, *MemoryRepairRow) error, query string, args ...any) ([]MemoryRepairRow, error) {
	rows, err := r.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []MemoryRepairRow
	for rows.Next() {
		var m MemoryRepairRow
		if err := scan(rows, &m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
