package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/db"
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

// modelSelectionHistory is the narrow data-access port the model-shift logic
// depends on, so the pipeline reads the model_selection_events ledger through an
// interface (implemented by db.ModelSelectionRepository) rather than embedding
// raw SQL. The routing-score interpretation below stays in the pipeline.
type modelSelectionHistory interface {
	PreviousSelectedModel(ctx context.Context, sessionID, currentTurnID string) (string, error)
	TurnMetascoreJSON(ctx context.Context, turnID string) (string, bool)
}

// modelSelectionRepo returns the injected model-selection port, falling back to
// one built from the store when the pipeline was constructed as a literal
// (e.g. in tests) without wiring modelHistory. annotateModelShiftNotice already
// guards p.store == nil, so the fallback always has a non-nil store.
func (p *Pipeline) modelSelectionRepo() modelSelectionHistory {
	if p.modelHistory != nil {
		return p.modelHistory
	}
	return db.NewModelSelectionRepository(p.store)
}

func (p *Pipeline) previousSelectedModel(ctx context.Context, sessionID, currentTurnID string) (string, error) {
	return p.modelSelectionRepo().PreviousSelectedModel(ctx, sessionID, currentTurnID)
}

func (p *Pipeline) currentTurnRoutingScores(ctx context.Context, turnID, previousModel, currentModel string) (float64, float64, bool) {
	raw, ok := p.modelSelectionRepo().TurnMetascoreJSON(ctx, turnID)
	if !ok {
		return 0, 0, false
	}

	var rows []routingScoreEvidence
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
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
