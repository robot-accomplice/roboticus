package db

import (
	"context"

	"roboticus/internal/core"
)

// Volatile tool-event hygiene constants — moved from cmd/admin so the maintenance
// hygiene can run on the daemon's own connection (routed) as well as locally.
const (
	volatileToolEventReason      = "volatile tool-event (non-durable operational state)"
	volatileToolEventDiagnosis   = "volatile_tool_event"
	volatileToolEventStateReason = "volatile tool-event; not durable knowledge"
)

// volatileToolEventMarkers mirror internal/agent/memory.shouldSkipVolatileToolEventMemory:
// tool outputs recording one-time mutable-state mutations, failures/rejections,
// empty results, or raw HTTP transport are not durable knowledge. The formation
// filter stops new ones; this list lets `mechanic --repair` quarantine pre-existing
// active tool-event rows that predate the filter (the cron-confabulation source,
// where a stale "created cron job X" resurfaced as a current fact). Keep in sync
// with the formation filter. Lowercased; matched against lower()ed columns.
var volatileToolEventMarkers = []string{
	"created cron", "deleted cron", "updated cron job", "scheduled cron job",
	"created task", "deleted task", "cancelled task", "canceled task",
	"rejected]", "error:",
	"no memories found", "no results", "nothing found", "no matching",
	"http/1.", "http/2", "http/3",
}

// repairVolatileToolEventMemories quarantines and stales active tool-event memories
// whose content records a non-durable operational event (one-time mutable-state
// mutations, failures/rejections, empty results, transport noise). These were the
// cron-confabulation source: a stale "created cron job X" tool-event resurfaced via
// retrieval as a current fact. The formation filter blocks new ones; this repair
// neutralizes pre-existing rows so production self-heals via `mechanic --repair`
// instead of manual SQL. Non-destructive (memory_state='stale') and idempotent.
func (s *Store) repairVolatileToolEventMemories(ctx context.Context, retentionDays int) (staledRows int64, quarantinedRows int64, err error) {
	if retentionDays <= 0 {
		retentionDays = core.DefaultMechanicQuarantineRetentionDays
	}
	semClause, semArgs := likeAnyClause([]string{"value", "key"}, volatileToolEventMarkers)
	epiClause, epiArgs := likeAnyClause([]string{"content"}, volatileToolEventMarkers)

	semIDs, err := s.collectRowIDs(ctx,
		`SELECT id FROM semantic_memory
		  WHERE memory_state IN ('active', 'promoted') AND category = 'tool_event' AND `+semClause, semArgs...)
	if err != nil {
		return 0, 0, err
	}
	epiIDs, err := s.collectRowIDs(ctx,
		`SELECT id FROM episodic_memory
		  WHERE memory_state IN ('active', 'promoted') AND classification = 'tool_event' AND `+epiClause, epiArgs...)
	if err != nil {
		return 0, 0, err
	}

	for _, spec := range []struct {
		table string
		ids   []string
	}{
		{table: tableSemanticMemory, ids: semIDs},
		{table: tableEpisodicMemory, ids: epiIDs},
	} {
		records, qErr := s.QuarantineRows(ctx, MechanicQuarantineOptions{
			SourceTable:   spec.table,
			SourceIDs:     spec.ids,
			Reason:        volatileToolEventReason,
			Diagnosis:     volatileToolEventDiagnosis,
			RetentionDays: retentionDays,
		})
		if qErr != nil {
			return 0, quarantinedRows, qErr
		}
		quarantinedRows += int64(len(records))
	}

	res, err := s.ExecContext(ctx,
		`UPDATE semantic_memory SET memory_state = 'stale', state_reason = ?
		  WHERE memory_state IN ('active', 'promoted') AND category = 'tool_event' AND `+semClause,
		append([]any{volatileToolEventStateReason}, semArgs...)...)
	if err != nil {
		return staledRows, quarantinedRows, err
	}
	if n, cErr := res.RowsAffected(); cErr == nil {
		staledRows += n
	}

	res, err = s.ExecContext(ctx,
		`UPDATE episodic_memory SET memory_state = 'stale', state_reason = ?
		  WHERE memory_state IN ('active', 'promoted') AND classification = 'tool_event' AND `+epiClause,
		append([]any{volatileToolEventStateReason}, epiArgs...)...)
	if err != nil {
		return staledRows, quarantinedRows, err
	}
	if n, cErr := res.RowsAffected(); cErr == nil {
		staledRows += n
	}

	return staledRows, quarantinedRows, nil
}
