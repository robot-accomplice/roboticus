package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"roboticus/internal/core"
)

// AgencyBoundsRepository persists operator-defined agency bounds and computes proposal acceptance stats.
type AgencyBoundsRepository struct {
	store *Store
}

// NewAgencyBoundsRepository creates a repository for agency bounds and proposal stats.
func NewAgencyBoundsRepository(store *Store) *AgencyBoundsRepository {
	return &AgencyBoundsRepository{store: store}
}

// ListBounds returns all saved operator agency bounds ordered by scenario_id.
func (r *AgencyBoundsRepository) ListBounds(ctx context.Context) ([]core.AgencyBound, error) {
	if r.store == nil {
		return nil, nil
	}
	rows, err := r.store.QueryContext(ctx, `
		SELECT scenario_id, action_class, posture, source, updated_at
		  FROM agency_bounds
		 ORDER BY scenario_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []core.AgencyBound
	for rows.Next() {
		var b core.AgencyBound
		if err := rows.Scan(&b.ScenarioID, &b.ActionClass, &b.Posture, &b.Source, &b.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// UpsertBounds saves one or more operator agency bounds in a single transaction.
func (r *AgencyBoundsRepository) UpsertBounds(ctx context.Context, bounds []core.AgencyBound) error {
	nowMs := time.Now().UnixMilli()
	return r.store.InTx(ctx, func(tx *sql.Tx) error {
		for _, b := range bounds {
			src := b.Source
			if src == "" {
				src = "questionnaire"
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO agency_bounds (scenario_id, action_class, posture, source, updated_at)
				VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(scenario_id) DO UPDATE SET
					action_class = excluded.action_class,
					posture = excluded.posture,
					source = excluded.source,
					updated_at = excluded.updated_at`,
				b.ScenarioID, b.ActionClass, b.Posture, src, nowMs); err != nil {
				return err
			}
		}
		return nil
	})
}

// GetIdea returns a single inspiration_ideas row by id, or sql.ErrNoRows if missing.
func (r *AgencyBoundsRepository) GetIdea(ctx context.Context, id string) (core.AgencyInspirationRow, error) {
	var row core.AgencyInspirationRow
	var evJSON string
	err := r.store.QueryRowContext(ctx, `
		SELECT id, title, rationale, next_step, evidence_json, status, created_at
		  FROM inspiration_ideas WHERE id = ?`, id).
		Scan(&row.ID, &row.Title, &row.Rationale, &row.NextStep, &evJSON, &row.Status, &row.CreatedAt)
	if err != nil {
		return row, err
	}
	_ = json.Unmarshal([]byte(evJSON), &row.EvidenceRefs)
	return row, nil
}

// ProposalStats returns pending, accepted, rejected counts and acceptance rate over inspiration_ideas.
func (r *AgencyBoundsRepository) ProposalStats(ctx context.Context) (core.AgencyProposalStats, error) {
	var st core.AgencyProposalStats
	if r.store == nil {
		return st, nil
	}
	rows, err := r.store.QueryContext(ctx, `
		SELECT status, COUNT(*) FROM inspiration_ideas GROUP BY status`)
	if err != nil {
		return st, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return st, err
		}
		switch status {
		case "pending":
			st.Pending = count
		case "accepted":
			st.Accepted = count
		case "rejected":
			st.Rejected = count
		}
	}
	decided := st.Accepted + st.Rejected
	if decided > 0 {
		st.AcceptanceRate = float64(st.Accepted) / float64(decided)
	}
	return st, rows.Err()
}
