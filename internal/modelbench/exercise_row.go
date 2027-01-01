package modelbench

import (
	"encoding/json"

	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// ExerciseResultRowFrom maps a scored prompt outcome to its persistable row.
//
// It exists because two callers built this row independently, the CLI runner and the daemon's
// exercise endpoint, and they had already drifted: the daemon's copy dropped ArtifactEvidence
// entirely, so a coding row persisted through the API carried no machine evidence for its grade
// and nobody could tell from the stored row that anything was missing. A field added to one copy
// is a field silently absent from the other, and the whole point of persisting the grading
// rationale is that it survives to be argued with later.
//
// model is passed separately because the daemon path knows the model it dispatched to, which is
// not always what the outcome carries.
func ExerciseResultRowFrom(runID, model string, o llm.PromptOutcome) db.ExerciseResultRow {
	errMsg := ""
	if o.Err != nil {
		errMsg = o.Err.Error()
	}
	artifactEvidence := ""
	if o.ArtifactEvidence != nil {
		if raw, err := json.Marshal(o.ArtifactEvidence); err == nil {
			artifactEvidence = string(raw)
		}
	}
	return db.ExerciseResultRow{
		ID:               db.NewID(),
		RunID:            runID,
		TurnID:           o.TurnID,
		Model:            model,
		IntentClass:      o.Prompt.Intent.String(),
		Complexity:       o.Prompt.Complexity.String(),
		Prompt:           o.Prompt.Prompt,
		Content:          o.Content,
		Quality:          o.Quality,
		LatencyMs:        o.LatencyMs,
		PhaseTimings:     MarshalExercisePhaseTimings(o.PhaseTimings),
		ArtifactEvidence: artifactEvidence,
		GradingReasons:   o.GradingReasons,
		LedgerFault:      o.LedgerFault,
		Passed:           o.Passed,
		ResultClass:      string(o.OutcomeClass),
		ErrorMsg:         errMsg,
		ResourceStart:    o.ResourceStart,
		ResourceEnd:      o.ResourceEnd,
		ModelStateStart:  o.ModelStateStart,
		ModelStateEnd:    o.ModelStateEnd,
	}
}
