// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/api/routes"
)

// handleComparisonRunExerciseControl starts a background exercise of one model
// through the real pipeline (routes.RunModelExercise — the same tested path the CLI
// and HTTP route use), populating the comparison scorecard. It is fire-and-forget:
// the control returns immediately with started=true; the model shows as running in
// the comparison snapshot until the run finishes, then the scorecard re-pushes.
//
// This is host-disruptive + inference-costly (the CLI gates it behind quiescence
// confirmation), so the dashboard fires it only after an explicit confirm modal.
func handleComparisonRunExerciseControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	model := strings.TrimSpace(stringFromPatch(cmd.Patch, "model"))
	if model == "" {
		return controlErrorWithRequest("models.comparison.run_exercise.error", "missing_model", "a model is required", nil, requestID)
	}
	if deps.Pipeline == nil || deps.Store == nil {
		return controlErrorWithRequest("models.comparison.run_exercise.error", "unavailable", "the exercise runner is unavailable", nil, requestID)
	}
	if !exerciseRuns.start(model) {
		return controlErrorWithRequest("models.comparison.run_exercise.error", "already_running", "an exercise for this model is already running", nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicComparison)
	}

	go func() {
		defer func() {
			exerciseRuns.finish(model)
			if deps.Bus != nil {
				deps.Bus.NotifyTopicChanged(TopicComparison)
			}
			if rec := recover(); rec != nil {
				log.Error().Interface("panic", rec).Str("model", model).Msg("run-exercise: panic in background exercise")
			}
		}()
		if _, err := routes.RunModelExercise(context.Background(), deps.Pipeline, deps.Store, deps.Config, deps.AgentName, model, deps.Bus); err != nil {
			log.Warn().Err(err).Str("model", model).Msg("run-exercise: background exercise failed")
		}
	}()

	return ServerMessage{
		Type:      "models.comparison.run_exercise.response",
		Data:      map[string]any{"request_id": requestID, "model": model, "started": true},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
