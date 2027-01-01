package db

import (
	"context"
	"time"
)

// repairAgedModelSelectionEvents caps model_selection_events by AGE, independent
// of the parent turn/session lifecycle. Same per-turn diagnostic class and same
// unbounded-growth story as repairAgedPipelineTraces (~46MB at outage time, pruned
// only on session-cascade before this). No child table references it, so a single
// set-based DELETE on the age cutoff suffices; reuses the same RCA-floor rationale.
func (s *Store) repairAgedModelSelectionEvents(ctx context.Context, retentionDays int, now time.Time) (int64, error) {
	return s.pruneByRetentionRule(ctx, retentionRule{
		Tables:           []string{"model_selection_events"},
		CutoffColumn:     "created_at",
		MinRetentionDays: turnDiagnosticRetentionMinDays,
	}, retentionDays, now)
}

// repairStaleDeadTasks removes abandoned pending orchestration tasks older than
// staleDeadTaskRetentionDays. Conservative: only 'pending' tasks of the
// orchestration source past the cutoff — a task that advanced to any terminal or
// in-progress status, or that is recent, is left alone. Set-based single DELETE.
func (s *Store) repairStaleDeadTasks(ctx context.Context, now time.Time) (int64, error) {
	return s.pruneByRetentionRule(ctx, retentionRule{
		Tables:         []string{"tasks"},
		CutoffColumn:   "created_at",
		ExtraWhere:     "source = ? AND status = 'pending'",
		ExtraWhereArgs: []any{staleDeadTaskSource},
		RetentionDays:  staleDeadTaskRetentionDays,
	}, 0, now)
}
