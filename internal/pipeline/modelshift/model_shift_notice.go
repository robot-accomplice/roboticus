// Package modelshift tells whether the model of this turn differs from the model the session
// selected before, and whether the routing evidence of this turn expects lower behavioral fitness
// from the new model. It never imports internal/pipeline.
package modelshift

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const degradationMargin = 0.05

type routingScoreEvidence struct {
	Model     string `json:"model"`
	Provider  string `json:"provider"`
	Selected  bool   `json:"selected"`
	Breakdown struct {
		FinalScore float64 `json:"final_score"`
	} `json:"breakdown"`
}

// History is the narrow data-access port the model-shift logic depends on, so the pipeline reads
// the model_selection_events ledger through an interface (implemented by
// db.ModelSelectionRepository) rather than embedding raw SQL. The routing-score interpretation
// stays in this package.
type History interface {
	PreviousSelectedModel(ctx context.Context, sessionID, currentTurnID string) (string, error)
	TurnMetascoreJSON(ctx context.Context, turnID string) (string, bool)
}

// Notice is a model switch between the previous selected model and the model of this turn.
type Notice struct {
	From     string
	To       string
	Degraded bool
	Warning  string
}

// Detect returns the notice for a model switch, and false when there is no switch to report.
func Detect(ctx context.Context, h History, model, sessionID, turnID string) (Notice, bool) {
	current := strings.TrimSpace(model)
	if current == "" || sessionID == "" || turnID == "" {
		return Notice{}, false
	}

	previous, err := h.PreviousSelectedModel(ctx, sessionID, turnID)
	if err != nil || previous == "" || sameModelSpec(previous, current) {
		return Notice{}, false
	}

	degraded := false
	if priorScore, currentScore, ok := currentTurnRoutingScores(ctx, h, turnID, previous, current); ok {
		degraded = currentScore+degradationMargin < priorScore
	}

	n := Notice{From: previous, To: current}
	if degraded {
		n.Degraded = true
		n.Warning = fmt.Sprintf("Model switched from %s to %s; routing evidence expects lower behavioral fitness.", previous, current)
		return n, true
	}
	n.Warning = fmt.Sprintf("Model switched from %s to %s.", previous, current)
	return n, true
}

func currentTurnRoutingScores(ctx context.Context, h History, turnID, previousModel, currentModel string) (float64, float64, bool) {
	raw, ok := h.TurnMetascoreJSON(ctx, turnID)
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
