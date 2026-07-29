package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/rs/zerolog/log"

	"roboticus/internal/hostresources"
	"roboticus/internal/modelstate"
)

const exerciseResultInsertSQL = `INSERT INTO exercise_results (id, run_id, turn_id, model, intent_class, complexity, prompt, content, quality, latency_ms, phase_timings_json, artifact_evidence_json, passed, result_class, error_msg, resource_start_json, resource_end_json, model_state_start_json, model_state_end_json, grading_reasons_json, ledger_fault)
		 VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, NULLIF(?, ''), ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''))`

// marshalGradingReasons renders the reasons as JSON, empty when there are none so the column
// stays NULL rather than holding a literal "null" or "[]" that a reader must special-case.
func marshalGradingReasons(reasons []string) string {
	if len(reasons) == 0 {
		return ""
	}
	b, err := json.Marshal(reasons)
	if err != nil {
		return ""
	}
	return string(b)
}

func exerciseResultArgs(row ExerciseResultRow) []any {
	passed := 0
	if row.Passed {
		passed = 1
	}
	return []any{
		row.ID, row.RunID, row.TurnID, row.Model, row.IntentClass, row.Complexity,
		row.Prompt, row.Content, row.Quality, row.LatencyMs, row.PhaseTimings, row.ArtifactEvidence, passed, row.ResultClass, row.ErrorMsg,
		hostresources.Marshal(row.ResourceStart), hostresources.Marshal(row.ResourceEnd), modelstate.Marshal(row.ModelStateStart), modelstate.Marshal(row.ModelStateEnd),
		marshalGradingReasons(row.GradingReasons), row.LedgerFault,
	}
}

// InsertExerciseResult persists a single exercise prompt result (its own write transaction).
func InsertExerciseResult(ctx context.Context, store *Store, row ExerciseResultRow) error {
	_, err := store.ExecContext(ctx, exerciseResultInsertSQL, exerciseResultArgs(row)...)
	if err != nil {
		log.Warn().Err(err).Str("model", row.Model).Msg("exercise: failed to persist result")
	}
	return err
}

// InsertExerciseResults persists a BATCH of exercise results in ONE transaction. The
// per-row InsertExerciseResult acquires the SQLite writer lock once PER ROW; over a long
// exercise that churns the lock and can starve a concurrent daemon's API handlers (the
// observed wedge). Batching acquires the writer lock once per chunk and far less often,
// leaving gaps for other writers so a daemon and an exercise can run concurrently.
// Exercise results are loss-tolerant (re-runnable), so trading per-row durability for an
// infrequent lock-hold is the right call HERE -- never for financial/audit/security writes.
func InsertExerciseResults(ctx context.Context, store *Store, rows []ExerciseResultRow) error {
	if store == nil {
		return fmt.Errorf("exercise store is required")
	}
	if len(rows) == 0 {
		return nil
	}
	err := store.InTx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, exerciseResultInsertSQL)
		if err != nil {
			return err
		}
		defer func() { _ = stmt.Close() }()
		for _, row := range rows {
			if _, err := stmt.ExecContext(ctx, exerciseResultArgs(row)...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		log.Warn().Err(err).Int("rows", len(rows)).Msg("exercise: failed to persist result batch")
	}
	return err
}
