package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const modelShiftDegradationMargin = 0.05

type routingScoreEvidence struct {
	Model     string `json:"model"`
	Provider  string `json:"provider"`
	Selected  bool   `json:"selected"`
	Breakdown struct {
		FinalScore float64 `json:"final_score"`
	} `json:"breakdown"`
}

func (p *Pipeline) annotateModelShiftNotice(ctx context.Context, outcome *Outcome, sessionID, turnID string) {
	if p == nil || p.store == nil || outcome == nil {
		return
	}
	current := strings.TrimSpace(outcome.Model)
	if current == "" || sessionID == "" || turnID == "" {
		return
	}

	previous, err := p.previousSelectedModel(ctx, sessionID, turnID)
	if err != nil || previous == "" || sameModelSpec(previous, current) {
		return
	}

	degraded := false
	if priorScore, currentScore, ok := p.currentTurnRoutingScores(ctx, turnID, previous, current); ok {
		degraded = currentScore+modelShiftDegradationMargin < priorScore
	}

	outcome.ModelShiftFrom = previous
	outcome.ModelShiftTo = current
	if degraded {
		outcome.ModelShiftDegraded = true
		outcome.ModelShiftWarning = fmt.Sprintf("Model switched from %s to %s; routing evidence expects lower behavioral fitness.", previous, current)
		return
	}
	outcome.ModelShiftWarning = fmt.Sprintf("Model switched from %s to %s.", previous, current)
}

func (p *Pipeline) previousSelectedModel(ctx context.Context, sessionID, currentTurnID string) (string, error) {
	var previous sql.NullString
	err := p.store.QueryRowContext(ctx,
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

func (p *Pipeline) currentTurnRoutingScores(ctx context.Context, turnID, previousModel, currentModel string) (float64, float64, bool) {
	var raw sql.NullString
	err := p.store.QueryRowContext(ctx,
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
		return 0, 0, false
	}

	var rows []routingScoreEvidence
	if err := json.Unmarshal([]byte(raw.String), &rows); err != nil {
		return 0, 0, false
	}
	scoreByModel := make(map[string]float64, len(rows)*2)
	for _, row := range rows {
		score := row.Breakdown.FinalScore
		if model := strings.TrimSpace(row.Model); model != "" {
			scoreByModel[modelScoreKey(model)] = score
		}
		if row.Provider != "" && row.Model != "" {
			scoreByModel[modelScoreKey(row.Provider+"/"+row.Model)] = score
		}
	}

	priorScore, priorOK := scoreByModel[modelScoreKey(previousModel)]
	currentScore, currentOK := scoreByModel[modelScoreKey(currentModel)]
	if !priorOK || !currentOK {
		return 0, 0, false
	}
	return priorScore, currentScore, true
}

func sameModelSpec(a, b string) bool {
	return modelScoreKey(a) == modelScoreKey(b)
}

func modelScoreKey(model string) string {
	return strings.ToLower(strings.TrimSpace(model))
}
