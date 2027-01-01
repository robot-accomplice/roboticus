// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/api/routes"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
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
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	model := strings.TrimSpace(stringFromPatch(cmd.Patch, "model"))
	if model == "" {
		return controlErrorWithRequest("models.comparison.run_exercise.error", "missing_model", "a model is required", nil, requestID)
	}
	if deps.Pipeline == nil || deps.Store == nil {
		return controlErrorWithRequest("models.comparison.run_exercise.error", "unavailable", "the exercise runner is unavailable", nil, requestID)
	}
	// Close any orphaned (aborted/crashed) runs first so a stale 'running' row can't
	// falsely block a new benchmark, then apply the cross-process duplicate guard: a
	// `models exercise` CLI run (or another daemon) records a running baseline_run in
	// the shared DB; refuse to start a second concurrent benchmark of the same model,
	// which would interleave scorecard writes.
	_, _ = db.CloseOrphanedBenchmarks(context.Background(), deps.Store, db.DefaultBenchmarkStaleAfter)
	if running, err := db.RunningBenchmarks(context.Background(), deps.Store, db.DefaultBenchmarkStaleAfter); err == nil {
		if rb, ok := running[model]; ok {
			return controlErrorWithRequest("models.comparison.run_exercise.error", "already_running",
				fmt.Sprintf("a benchmark for %s is already underway (run %s, started by %s at %s); let it finish or cancel it first", model, rb.RunID, rb.Initiator, rb.StartedAt), nil, requestID)
		}
	}
	if !exerciseRuns.start(model) {
		return controlErrorWithRequest("models.comparison.run_exercise.error", "already_running", "an exercise for this model is already running", nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicComparison)
	}

	// Each completed prompt advances the per-model progress bar (pushed live).
	onProgress := func(done, total int) {
		exerciseRuns.progress(model, done, total)
		if deps.Bus != nil {
			deps.Bus.NotifyTopicChanged(TopicComparison)
		}
	}
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				exerciseRuns.fail(model, "exercise panicked")
				if deps.Bus != nil {
					deps.Bus.NotifyTopicChanged(TopicComparison)
				}
				log.Error().Interface("panic", rec).Str("model", model).Msg("run-exercise: panic in background exercise")
			}
		}()
		// On failure, keep a failed entry (with reason) so the UI surfaces it rather
		// than the spinner silently clearing (no-silent-failures); on success, clear.
		if _, err := routes.RunModelExercise(context.Background(), deps.Pipeline, pipeline.PresetBenchmarkControlSurface(), deps.Store, deps.CurrentConfig(), deps.AgentName, model, deps.Bus, onProgress); err != nil {
			exerciseRuns.fail(model, err.Error())
			log.Warn().Err(err).Str("model", model).Msg("run-exercise: background exercise failed")
		} else {
			exerciseRuns.finish(model)
		}
		if deps.Bus != nil {
			deps.Bus.NotifyTopicChanged(TopicComparison)
		}
	}()

	return ServerMessage{
		Type:      "models.comparison.run_exercise.response",
		Data:      map[string]any{wsFieldRequestID: requestID, "model": model, "started": true},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
