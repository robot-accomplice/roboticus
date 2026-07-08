package db

import (
	"context"
	"strings"
	"time"

	"roboticus/internal/core"
)

// Hygiene constants — moved from cmd/admin so the maintenance hygiene can run on
// the daemon's own connection (routed) as well as locally.
const (
	falseCapabilityDenialReason    = "false capability denial"
	falseCapabilityDenialDiagnosis = "capability_denial"
	falseCapabilityStateReason     = "false capability denial; non-reinforcing"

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

// HygieneReport summarizes a RunHygiene pass.
type HygieneReport struct {
	OrphanReactTraces     int64 `json:"orphan_react_traces"`
	StaledMemories        int64 `json:"staled_memories"`
	QuarantinedRows       int64 `json:"quarantined_rows"`
	DeletedFacts          int64 `json:"deleted_facts"`
	InactiveIndexRows     int64 `json:"inactive_index_rows"`
	InactiveFTSRows       int64 `json:"inactive_fts_rows"`
	InactiveEmbeddingRows int64 `json:"inactive_embedding_rows"`
	ReactivatedFTSRows    int64 `json:"reactivated_fts_rows"`
	// Post-repair index-coverage gauge (RCA CC-3 observability): active memory vs how
	// many active rows are STILL missing their FTS row after the reactivation rebuild.
	// A non-zero AfterRepair count is a red flag — recall is still partially dark and
	// the rebuild did not fully heal (surfaced in the mechanic hygiene report).
	ActiveMemoryTotal           int64 `json:"active_memory_total"`
	ActiveMemoryMissingFTSAfter int64 `json:"active_memory_missing_fts_after"`
	PurgedQuarantine            int64 `json:"purged_quarantine"`

	VolatileToolEventStaled      int64 `json:"volatile_tool_event_staled"`
	VolatileToolEventQuarantined int64 `json:"volatile_tool_event_quarantined"`

	ForeignIdentityMemoryStaled      int64 `json:"foreign_identity_memory_staled"`
	ForeignIdentityMemoryQuarantined int64 `json:"foreign_identity_memory_quarantined"`

	AgencyAccretionPruned       int64 `json:"agency_accretion_pruned"`
	AgencyChurnQuestionsRemoved int64 `json:"agency_churn_questions_removed"`
	AgencyDecisionsPruned       int64 `json:"agency_decisions_pruned"`

	// Schema-registry reconcile (GAP 5) — the trust anchor.
	SchemaTablesRegistered int64 `json:"schema_tables_registered"`
	SchemaRowCountsFixed   int64 `json:"schema_row_counts_fixed"`
	SchemaStaleEntries     int64 `json:"schema_stale_entries"`

	// Coverage passes (GAP 2/3/4).
	ForeignIdentityResiduePurged int64 `json:"foreign_identity_residue_purged"`
	MisclassifiedFinancialEvents int64 `json:"misclassified_financial_events"`
	GarbageKnowledgeFacts        int64 `json:"garbage_knowledge_facts"`

	// Recovery-artifact table cleanup (GAP 1) — `.recover` residue.
	RecoveryArtifactTablesDropped int64 `json:"recovery_artifact_tables_dropped"`
	RecoveryArtifactRowsExported  int64 `json:"recovery_artifact_rows_exported"`

	// Recurring-source cleanup passes (v1.3.0):
	//   - orphaned session-scoped dependents whose session no longer exists;
	//   - abandoned pending orchestration tasks past the stale-task retention.
	OrphanedSessionRowsRemoved int64 `json:"orphaned_session_rows_removed"`
	StaleDeadTasksRemoved      int64 `json:"stale_dead_tasks_removed"`
	AgedTurnDiagnosticsRemoved int64 `json:"aged_turn_diagnostics_removed"`

	// Sibling per-turn diagnostic tables age-capped alongside turn_diagnostic_events
	// (same unbounded-growth class; pruned only on session-cascade before this).
	// react_traces children are FK-ordered ahead of their pipeline_traces parents.
	AgedPipelineTracesRemoved       int64 `json:"aged_pipeline_traces_removed"`
	AgedReactTracesRemoved          int64 `json:"aged_react_traces_removed"`
	AgedModelSelectionEventsRemoved int64 `json:"aged_model_selection_events_removed"`

	// Long-demoted (memory_state='stale') episodic/semantic memory pruned past the
	// stale-memory retention — completing the temporal-decay lifecycle so the decayed
	// tier can't grow unbounded (the active brain is never touched).
	AgedStaleMemoryRemoved int64 `json:"aged_stale_memory_removed"`
	ColdMemoryDemoted      int64 `json:"cold_memory_demoted"`

	// StuckPlannedDelegationsFailed counts delegation outcomes healed from a
	// never-dispatched 'planned' state to a terminal 'failed' (the #20 backlog).
	StuckPlannedDelegationsFailed int64 `json:"stuck_planned_delegations_failed"`

	// ExpiredSessions counts stale 'active' sessions transitioned to 'expired'
	// because no session governor was wired in the Go port (the #1 backlog).
	ExpiredSessions int64 `json:"expired_sessions"`

	// Aborted/orphaned benchmark runs left 'running' by a crashed process, closed so
	// they stop falsely blocking the cross-process exercise dedup and polluting history.
	OrphanedBenchmarksClosed int64 `json:"orphaned_benchmarks_closed"`
}

// RunHygiene runs the operator-grade memory/state hygiene repairs as a single
// pipeline: orphan react-trace cleanup, false capability-denial quarantine,
// inactive derived-row pruning, and quarantine retention. It lives in the db
// layer so `mechanic --repair` can route it through the running daemon (its own
// connection) instead of opening the live database from a second process.
func (s *Store) RunHygiene(ctx context.Context, retentionDays int, now time.Time) (HygieneReport, error) {
	ctx = core.WithDBWriter(ctx, core.DBWriterHygiene) // tag every hygiene write for per-subsystem contention accounting
	var r HygieneReport
	var err error

	// GAP 5 runs first: the schema registry is the trust anchor — every other
	// pass reasons about which tables exist and how many rows they hold, so the
	// registry must reflect reality before anything else acts.
	if r.SchemaTablesRegistered, r.SchemaRowCountsFixed, r.SchemaStaleEntries, err = s.reconcileSchemaRegistry(ctx); err != nil {
		return r, err
	}
	if r.ForeignIdentityResiduePurged, err = s.purgeForeignIdentityResidue(ctx, retentionDays); err != nil {
		return r, err
	}
	if r.MisclassifiedFinancialEvents, err = s.repairMisclassifiedFinancialEvents(ctx, retentionDays); err != nil {
		return r, err
	}
	if r.GarbageKnowledgeFacts, err = s.repairGarbageKnowledgeFacts(ctx, retentionDays); err != nil {
		return r, err
	}
	// GAP 1 runs after GAP 5: reconcileSchemaRegistry registers every sqlite_master
	// table (including `.recover` residue), so this pass must key on the column
	// signature, then export-first and drop the matched residue tables.
	if r.RecoveryArtifactTablesDropped, r.RecoveryArtifactRowsExported, err = s.repairRecoveryArtifactTables(ctx, false, now); err != nil {
		return r, err
	}

	if r.OrphanReactTraces, err = s.repairOrphanReactTraces(ctx); err != nil {
		return r, err
	}
	if r.StaledMemories, r.QuarantinedRows, r.DeletedFacts, err = s.repairFalseCapabilityDenialMemories(ctx, retentionDays); err != nil {
		return r, err
	}
	if r.VolatileToolEventStaled, r.VolatileToolEventQuarantined, err = s.repairVolatileToolEventMemories(ctx, retentionDays); err != nil {
		return r, err
	}
	if r.ForeignIdentityMemoryStaled, r.ForeignIdentityMemoryQuarantined, err = s.repairForeignIdentityMemories(ctx, retentionDays); err != nil {
		return r, err
	}
	if r.InactiveIndexRows, r.InactiveFTSRows, r.InactiveEmbeddingRows, err = s.repairInactiveMemoryDerivedRows(ctx); err != nil {
		return r, err
	}
	// Inverse of the delete pass above: rebuild FTS for memories that are active but dark.
	// Reactivation (mig 083 / upsert / reinforce) heals base memory_state, but no FTS trigger
	// keys on memory_state, so a pruned->active memory stays unrecallable (RCA CC-3).
	if r.ReactivatedFTSRows, err = s.repairReactivatedMemoryDerivedRows(ctx); err != nil {
		return r, err
	}
	// Post-repair coverage gauge: after the rebuild above, how much active memory is
	// still dark to FTS. A non-zero AfterRepair count means recall did not fully heal
	// (RCA CC-3). Best-effort — a probe error must not fail the hygiene run.
	if health, herr := s.MemoryIndexHealth(ctx); herr == nil {
		r.ActiveMemoryTotal = health.ActiveTotal()
		r.ActiveMemoryMissingFTSAfter = health.MissingFTSTotal()
	}
	if r.PurgedQuarantine, err = s.PurgeExpiredMechanicQuarantine(ctx, now); err != nil {
		return r, err
	}
	if r.AgencyAccretionPruned, r.AgencyChurnQuestionsRemoved, r.AgencyDecisionsPruned, err = s.repairAgencyChurnArtifacts(ctx, retentionDays, now); err != nil {
		return r, err
	}
	if r.OrphanedSessionRowsRemoved, err = s.repairOrphanedSessionRows(ctx); err != nil {
		return r, err
	}
	if r.AgedTurnDiagnosticsRemoved, err = s.repairAgedTurnDiagnostics(ctx, retentionDays, now); err != nil {
		return r, err
	}
	if r.AgedReactTracesRemoved, r.AgedPipelineTracesRemoved, err = s.repairAgedPipelineTraces(ctx, retentionDays, now); err != nil {
		return r, err
	}
	if r.AgedModelSelectionEventsRemoved, err = s.repairAgedModelSelectionEvents(ctx, retentionDays, now); err != nil {
		return r, err
	}
	if r.ColdMemoryDemoted, err = s.repairColdMemory(ctx, now); err != nil {
		return r, err
	}
	if r.AgedStaleMemoryRemoved, err = s.repairAgedStaleMemory(ctx, now); err != nil {
		return r, err
	}
	if r.StaleDeadTasksRemoved, err = s.repairStaleDeadTasks(ctx, now); err != nil {
		return r, err
	}
	if r.StuckPlannedDelegationsFailed, err = s.repairStuckPlannedDelegations(ctx, now); err != nil {
		return r, err
	}
	if r.ExpiredSessions, err = s.repairExpiredSessions(ctx, now); err != nil {
		return r, err
	}
	if r.OrphanedBenchmarksClosed, err = CloseOrphanedBenchmarks(ctx, s, DefaultBenchmarkStaleAfter); err != nil {
		return r, err
	}
	// Surface the per-subsystem writer contention once per maintenance cycle (Rule 14)
	// so the accounting is visible in the log trail, not only via an in-process call.
	s.LogWriterContentionSummary()
	return r, nil
}

func (s *Store) repairOrphanReactTraces(ctx context.Context) (int64, error) {
	result, err := s.ExecContext(ctx,
		`DELETE FROM react_traces
		  WHERE pipeline_trace_id NOT IN (SELECT id FROM pipeline_traces)`)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// repairFalseCapabilityDenialMemories uses the default retention; callers that
// need a specific retention call repairFalseCapabilityDenialMemoriesWithRetention.
func (s *Store) repairFalseCapabilityDenialMemories(ctx context.Context, retentionDays int) (staledRows int64, quarantinedRows int64, deletedFacts int64, err error) {
	if retentionDays <= 0 {
		retentionDays = core.DefaultMechanicQuarantineRetentionDays
	}
	return s.repairFalseCapabilityDenialMemoriesWithRetention(ctx, retentionDays)
}

func (s *Store) repairFalseCapabilityDenialMemoriesWithRetention(ctx context.Context, retentionDays int) (staledRows int64, quarantinedRows int64, deletedFacts int64, err error) {
	pattern := `%capability%`
	toolPattern := `%tool%`
	browsePattern := `%browse%`
	playwrightPattern := `%playwright%`

	episodicIDs, err := s.collectRowIDs(ctx,
		`SELECT id FROM episodic_memory
		  WHERE memory_state = 'active'
		    AND (lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ?)
		    AND (lower(content) LIKE '%don''t have%' OR lower(content) LIKE '%do not have%' OR lower(content) LIKE '%cannot%' OR lower(content) LIKE '%can''t%' OR lower(content) LIKE '%not available%')`,
		pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, 0, 0, err
	}
	semanticIDs, err := s.collectRowIDs(ctx,
		`SELECT id FROM semantic_memory
		  WHERE memory_state = 'active'
		    AND (lower(value) LIKE ? OR lower(key) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ?)
		    AND (lower(value) LIKE '%don''t have%' OR lower(value) LIKE '%do not have%' OR lower(value) LIKE '%cannot%' OR lower(value) LIKE '%can''t%' OR lower(value) LIKE '%not available%')`,
		pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, 0, 0, err
	}
	factIDs, err := s.collectRowIDs(ctx,
		`SELECT id FROM knowledge_facts
		  WHERE (lower(subject) LIKE ? OR lower(object) LIKE ?)
		    AND (lower(object) LIKE ? OR lower(object) LIKE ? OR lower(object) LIKE ?)
		    AND (lower(subject) LIKE '%don''t have%' OR lower(subject) LIKE '%do not have%' OR lower(subject) LIKE '%cannot%' OR lower(subject) LIKE '%can''t%' OR lower(subject) LIKE '%not available%')`,
		pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, 0, 0, err
	}

	quarantinedRows, err = s.quarantineFalseCapabilityRows(ctx, retentionDays, episodicIDs, semanticIDs, factIDs)
	if err != nil {
		return 0, 0, 0, err
	}

	res, err := s.ExecContext(ctx,
		`UPDATE episodic_memory
		    SET memory_state = 'stale',
		        state_reason = ?
		  WHERE memory_state = 'active'
		    AND (lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ?)
		    AND (lower(content) LIKE '%don''t have%' OR lower(content) LIKE '%do not have%' OR lower(content) LIKE '%cannot%' OR lower(content) LIKE '%can''t%' OR lower(content) LIKE '%not available%')`,
		falseCapabilityStateReason, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, quarantinedRows, 0, err
	}
	if n, countErr := res.RowsAffected(); countErr == nil {
		staledRows += n
	}

	res, err = s.ExecContext(ctx,
		`UPDATE semantic_memory
		    SET memory_state = 'stale',
		        state_reason = ?
		  WHERE memory_state = 'active'
		    AND (lower(value) LIKE ? OR lower(key) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ?)
		    AND (lower(value) LIKE '%don''t have%' OR lower(value) LIKE '%do not have%' OR lower(value) LIKE '%cannot%' OR lower(value) LIKE '%can''t%' OR lower(value) LIKE '%not available%')`,
		falseCapabilityStateReason, pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return staledRows, quarantinedRows, 0, err
	}
	if n, countErr := res.RowsAffected(); countErr == nil {
		staledRows += n
	}

	res, err = s.ExecContext(ctx,
		`DELETE FROM knowledge_facts
		  WHERE (lower(subject) LIKE ? OR lower(object) LIKE ?)
		    AND (lower(object) LIKE ? OR lower(object) LIKE ? OR lower(object) LIKE ?)
		    AND (lower(subject) LIKE '%don''t have%' OR lower(subject) LIKE '%do not have%' OR lower(subject) LIKE '%cannot%' OR lower(subject) LIKE '%can''t%' OR lower(subject) LIKE '%not available%')`,
		pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return staledRows, quarantinedRows, 0, err
	}
	if n, countErr := res.RowsAffected(); countErr == nil {
		deletedFacts = n
	}
	return staledRows, quarantinedRows, deletedFacts, nil
}

// likeAnyClause builds an OR-joined "(lower(col) LIKE ? OR ...)" predicate over
// every (column, marker) pair, returning the SQL fragment and the matching
// %marker% arguments in the same order.
func likeAnyClause(columns, markers []string) (string, []any) {
	parts := make([]string, 0, len(columns)*len(markers))
	args := make([]any, 0, len(columns)*len(markers))
	for _, m := range markers {
		for _, c := range columns {
			parts = append(parts, "lower("+c+") LIKE ?")
			args = append(args, "%"+m+"%")
		}
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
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
		{table: "semantic_memory", ids: semIDs},
		{table: "episodic_memory", ids: epiIDs},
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

func (s *Store) collectRowIDs(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := s.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) quarantineFalseCapabilityRows(ctx context.Context, retentionDays int, episodicIDs, semanticIDs, factIDs []string) (int64, error) {
	total := int64(0)
	for _, spec := range []struct {
		table string
		ids   []string
	}{
		{table: "episodic_memory", ids: episodicIDs},
		{table: "semantic_memory", ids: semanticIDs},
		{table: "knowledge_facts", ids: factIDs},
	} {
		records, err := s.QuarantineRows(ctx, MechanicQuarantineOptions{
			SourceTable:   spec.table,
			SourceIDs:     spec.ids,
			Reason:        falseCapabilityDenialReason,
			Diagnosis:     falseCapabilityDenialDiagnosis,
			RetentionDays: retentionDays,
		})
		if err != nil {
			return total, err
		}
		total += int64(len(records))
	}
	return total, nil
}

func (s *Store) repairInactiveMemoryDerivedRows(ctx context.Context) (indexRows int64, ftsRows int64, embeddingRows int64, err error) {
	indexResult, err := s.ExecContext(ctx,
		`DELETE FROM memory_index
		  WHERE (
		      source_table IN ('semantic_memory', 'semantic')
		      AND NOT EXISTS (
		        SELECT 1 FROM semantic_memory sm
		         WHERE sm.id = memory_index.source_id
		           AND sm.memory_state = 'active'
		      )
		    )
		    OR (
		      source_table IN ('episodic_memory', 'episodic')
		      AND NOT EXISTS (
		        SELECT 1 FROM episodic_memory em
		         WHERE em.id = memory_index.source_id
		           AND em.memory_state IN ('active', 'promoted')
		      )
		    )`)
	if err != nil {
		return 0, 0, 0, err
	}
	if n, countErr := indexResult.RowsAffected(); countErr == nil {
		indexRows = n
	}

	ftsResult, err := s.ExecContext(ctx,
		`DELETE FROM memory_fts
		  WHERE (
		      source_table IN ('semantic_memory', 'semantic')
		      AND NOT EXISTS (
		        SELECT 1 FROM semantic_memory sm
		         WHERE sm.id = memory_fts.source_id
		           AND sm.memory_state = 'active'
		      )
		    )
		    OR (
		      source_table IN ('episodic_memory', 'episodic')
		      AND NOT EXISTS (
		        SELECT 1 FROM episodic_memory em
		         WHERE em.id = memory_fts.source_id
		           AND em.memory_state IN ('active', 'promoted')
		      )
		    )`)
	if err != nil {
		return indexRows, 0, 0, err
	}
	if n, countErr := ftsResult.RowsAffected(); countErr == nil {
		ftsRows = n
	}

	// Third derived structure: the vector index. Embeddings whose source memory is
	// no longer active still surface the stale content via semantic/vector retrieval,
	// bypassing the memory_state filter entirely (the cron-phantom resurfaced through
	// embeddings even after memory_index + memory_fts were cleaned). Scoped to memory
	// source tables only — session_messages / knowledge_facts embeddings are not
	// memory_state-tracked and must not be reaped here.
	embeddingResult, err := s.ExecContext(ctx,
		`DELETE FROM embeddings
		  WHERE (
		      source_table IN ('semantic_memory', 'semantic')
		      AND NOT EXISTS (
		        SELECT 1 FROM semantic_memory sm
		         WHERE sm.id = embeddings.source_id
		           AND sm.memory_state = 'active'
		      )
		    )
		    OR (
		      source_table IN ('episodic_memory', 'episodic')
		      AND NOT EXISTS (
		        SELECT 1 FROM episodic_memory em
		         WHERE em.id = embeddings.source_id
		           AND em.memory_state IN ('active', 'promoted')
		      )
		    )`)
	if err != nil {
		return indexRows, ftsRows, 0, err
	}
	if n, countErr := embeddingResult.RowsAffected(); countErr == nil {
		embeddingRows = n
	}

	return indexRows, ftsRows, embeddingRows, nil
}
