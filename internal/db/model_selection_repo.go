package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// ModelSelectionRepository reads the model_selection_events ledger for the
// pipeline's in-session model-shift logic. It exists so the pipeline depends on
// a narrow data-access port instead of embedding raw SQL: this fetches rows; the
// routing-score interpretation stays in the pipeline (the domain layer).
type ModelSelectionRepository struct {
	q Querier
}

// NewModelSelectionRepository creates a model-selection-history repository.
func NewModelSelectionRepository(q Querier) *ModelSelectionRepository {
	return &ModelSelectionRepository{q: q}
}

// PreviousSelectedModel returns the most recent selected_model for the session
// from a turn OTHER than currentTurnID, or "" when there is none.
func (r *ModelSelectionRepository) PreviousSelectedModel(ctx context.Context, sessionID, currentTurnID string) (string, error) {
	var previous sql.NullString
	err := r.q.QueryRowContext(ctx,
		`SELECT selected_model
		   FROM model_selection_events
		  WHERE session_id = ?
		    AND turn_id <> ?
		    AND selected_model IS NOT NULL
		    AND TRIM(selected_model) <> ''
		  ORDER BY created_at DESC, rowid DESC
		  LIMIT 1`,
		sessionID, currentTurnID,
	).Scan(&previous)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil || !previous.Valid {
		return "", err
	}
	return strings.TrimSpace(previous.String), nil
}

// TurnMetascoreJSON returns the most recent non-empty metascore_json for the
// turn and whether one was found. The caller parses it.
func (r *ModelSelectionRepository) TurnMetascoreJSON(ctx context.Context, turnID string) (string, bool) {
	var raw sql.NullString
	err := r.q.QueryRowContext(ctx,
		`SELECT metascore_json
		   FROM model_selection_events
		  WHERE turn_id = ?
		    AND metascore_json IS NOT NULL
		    AND TRIM(metascore_json) <> ''
		  ORDER BY created_at DESC, rowid DESC
		  LIMIT 1`,
		turnID,
	).Scan(&raw)
	if err != nil || !raw.Valid {
		return "", false
	}
	return raw.String, true
}
