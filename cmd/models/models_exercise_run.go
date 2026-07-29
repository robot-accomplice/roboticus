// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/hostresources"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"roboticus/internal/modelsampler"
	"strings"
)

func exerciseConfigFingerprint(config map[string]any) string {
	b, err := json.Marshal(config)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func currentGitRevision() string {
	out, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func startExerciseRun(ctx context.Context, store *db.Store, cfg core.Config, models []string, iterations int, config map[string]any, intentClass, promptFilter, warmupMode string) (string, error) {
	if store == nil {
		return "", fmt.Errorf("exercise store is required")
	}
	notes := ""
	if strings.TrimSpace(intentClass) != "" {
		notes = "intent filter: " + intentClass
	}
	if strings.TrimSpace(promptFilter) != "" {
		notes = strings.TrimSpace(fmt.Sprintf("%s prompt filter: %s", notes, promptFilter))
	}
	if strings.TrimSpace(warmupMode) != "" && warmupMode != string(llm.ExerciseWarmupAuto) {
		notes = strings.TrimSpace(fmt.Sprintf("%s warmup: %s", notes, warmupMode))
	}
	runID := db.NewID()
	if err := db.InsertBaselineRun(ctx, store, db.BaselineRunRow{
		RunID:             runID,
		Initiator:         "cli",
		Status:            "running",
		ModelCount:        len(models),
		Models:            models,
		Iterations:        iterations,
		ConfigFingerprint: exerciseConfigFingerprint(config),
		GitRevision:       currentGitRevision(),
		Notes:             notes,
		StartResources:    snapshotPtr(hostresources.Sample(ctx)),
		StartModelStates:  modelsampler.SampleMany(ctx, &cfg, models),
	}); err != nil {
		return "", err
	}
	return runID, nil
}

// buildExerciseResultRow maps a prompt outcome to its persistable row. Split from the
// writer so the exercise loop can BUFFER rows and flush them in batches
// (db.InsertExerciseResults) -- one writer-lock acquisition per chunk instead of per
// row, which keeps a long exercise from starving a concurrent daemon on the shared
// state.db (the observed wedge).
func buildExerciseResultRow(runID string, o llm.PromptOutcome) db.ExerciseResultRow {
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
		Model:            o.Model,
		IntentClass:      o.Prompt.Intent.String(),
		Complexity:       o.Prompt.Complexity.String(),
		Prompt:           o.Prompt.Prompt,
		Content:          o.Content,
		Quality:          o.Quality,
		LatencyMs:        o.LatencyMs,
		PhaseTimings:     modelbench.MarshalExercisePhaseTimings(o.PhaseTimings),
		ArtifactEvidence: artifactEvidence,
		Passed:           o.Passed,
		ResultClass:      string(o.OutcomeClass),
		ErrorMsg:         errMsg,
		ResourceStart:    o.ResourceStart,
		ResourceEnd:      o.ResourceEnd,
		ModelStateStart:  o.ModelStateStart,
		ModelStateEnd:    o.ModelStateEnd,
	}
}

func appendExerciseRunResult(ctx context.Context, store *db.Store, runID string, o llm.PromptOutcome) error {
	if store == nil {
		return fmt.Errorf("exercise store is required")
	}
	return db.InsertExerciseResult(ctx, store, buildExerciseResultRow(runID, o))
}

func completeExerciseRun(ctx context.Context, store *db.Store, cfg core.Config, runID, status, notes string, models []string) error {
	if store == nil {
		return fmt.Errorf("exercise store is required")
	}
	return db.CompleteBaselineRun(ctx, store, runID, status, notes, snapshotPtr(hostresources.Sample(ctx)), modelsampler.SampleMany(ctx, &cfg, models))
}

func flushExerciseScorecard(ctx context.Context, store *db.Store) error {
	if store == nil {
		return fmt.Errorf("exercise store is required")
	}
	if _, err := store.ExecContext(ctx, `DELETE FROM exercise_results`); err != nil {
		return err
	}
	_, err := store.ExecContext(ctx, `DELETE FROM baseline_runs`)
	return err
}

func resetExerciseScorecard(ctx context.Context, store *db.Store, model string) (int64, error) {
	if store == nil {
		return 0, fmt.Errorf("exercise store is required")
	}
	model = strings.TrimSpace(model)
	if model == "" {
		res, err := store.ExecContext(ctx, `DELETE FROM exercise_results`)
		if err != nil {
			return 0, err
		}
		cleared, _ := res.RowsAffected()
		if _, err := store.ExecContext(ctx, `DELETE FROM baseline_runs`); err != nil {
			return cleared, err
		}
		return cleared, nil
	}
	rows, err := store.QueryContext(ctx, `SELECT DISTINCT model FROM exercise_results`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	var cleared int64
	for rows.Next() {
		var stored string
		if err := rows.Scan(&stored); err != nil {
			return cleared, err
		}
		if !llm.ModelSpecsMatch(stored, model) {
			continue
		}
		res, err := store.ExecContext(ctx, `DELETE FROM exercise_results WHERE model = ?`, stored)
		if err != nil {
			return cleared, err
		}
		n, _ := res.RowsAffected()
		cleared += n
	}
	if err := rows.Err(); err != nil {
		return cleared, err
	}
	_, err = store.ExecContext(ctx, `
DELETE FROM baseline_runs
WHERE NOT EXISTS (
	SELECT 1 FROM exercise_results e WHERE e.run_id = baseline_runs.run_id
)`)
	return cleared, err
}

func exerciseConfigMap(cfg core.Config) map[string]any {
	var out map[string]any
	b, err := json.Marshal(cfg)
	if err != nil {
		return map[string]any{}
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return map[string]any{}
	}
	// Rendering is part of the measurement's IDENTITY, not an incidental of how the
	// command was invoked. A run whose progress table and activity line are being
	// drawn to a terminal is doing work a redirected run is not, and on a loaded
	// host that drawing competes with the inference being timed. Folding it into the
	// config fingerprint means an interactive run and a piped one can never be
	// mistaken for the same conditions when their numbers are compared later.
	//
	// The neighbouring lesson came from a co-resident session: an Android emulator
	// that looked memory-starved was actually bottlenecked on software rendering
	// into a host window, and going headless took a capture from >90s to 1.95s.
	// Same binary, same load. A model must never look slow because something drew a
	// progress bar.
	out["exercise_rendering_to_terminal"] = core.IsTerminalWriter(os.Stdout)
	return out
}

func snapshotPtr(s hostresources.Snapshot) *hostresources.Snapshot {
	return &s
}
