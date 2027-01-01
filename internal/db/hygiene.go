package db

import (
	"context"
	"strings"
	"time"

	"roboticus/internal/core"
)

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

	// Calendar references whose event ended longer ago than the retention window.
	AgedCalendarRefsRemoved int64 `json:"aged_calendar_refs_removed"`

	// Long-demoted (memory_state='stale') episodic/semantic memory pruned past the
	// stale-memory retention — completing the temporal-decay lifecycle so the decayed
	// tier can't grow unbounded (the active brain is never touched).
	AgedStaleMemoryRemoved int64 `json:"aged_stale_memory_removed"`
	ColdMemoryDemoted      int64 `json:"cold_memory_demoted"`

	// StuckPlannedDelegationsFailed counts delegation outcomes healed from a
	// never-dispatched 'planned' state to a terminal 'failed' (the #20 backlog).
	StuckPlannedDelegationsFailed int64 `json:"stuck_planned_delegations_failed"`

	// AgedTelemetryRemoved counts rows reclaimed from the standalone age-bounded tables
	// (telemetry/operational records answering to no parent lifecycle).
	AgedTelemetryRemoved int64 `json:"aged_telemetry_removed"`
	// CurationPayloadsCleared counts curation log rows whose model request and reply were cleared
	// past the diagnostics window; the rows stay as watermarks (hygiene_curation_payloads.go).
	CurationPayloadsCleared int64 `json:"curation_payloads_cleared"`

	// AgedUserDecidedRemoved counts rows reclaimed from the compliance-governed classes
	// (financial/audit/security) on the user-configured retention.* windows.
	AgedUserDecidedRemoved int64 `json:"aged_user_decided_removed"`

	// AgedExpiredSessionsReaped counts dormant expired sessions DELETED with their full
	// cascade (turns/messages/tool_calls/traces). Distinct from ExpiredSessions, which only
	// counts state flips: a nonzero ExpiredSessions with a permanently zero count here is the
	// signature of the unbounded-growth vector this reap closes.
	AgedExpiredSessionsReaped int64 `json:"aged_expired_sessions_reaped"`

	// ExpiredSessions counts stale 'active' sessions transitioned to 'expired'
	// because no session governor was wired in the Go port (the #1 backlog).
	ExpiredSessions int64 `json:"expired_sessions"`

	// Aborted/orphaned benchmark runs left 'running' by a crashed process, closed so
	// they stop falsely blocking the cross-process exercise dedup and polluting history.
	OrphanedBenchmarksClosed int64 `json:"orphaned_benchmarks_closed"`
}

// RetentionPolicy carries the operator's configured retention windows into hygiene.
//
// Named fields rather than positional ints on purpose: the quarantine window and the
// conversation window are both plain day counts that differ by 3x, and only one of them
// deletes the USER's data. A positional swap between them would be invisible at the call
// site and destructive at runtime, so the type makes that mistake unrepresentable.
type RetentionPolicy struct {
	// QuarantineDays bounds quarantine/telemetry retention (mechanic.quarantine_retention_days).
	// 0 = each repair's own floor.
	QuarantineDays int
	// SessionDays bounds how long a dormant conversation is kept (sessions.retention_days).
	// 0 = core.DefaultSessionRetentionDays; floored at core.SessionRetentionMinDays.
	SessionDays int
	// The compliance-governed windows (retention.*). Each 0 = the class default, resolved by
	// the caller from config; never "prune everything".
	FinancialDays int
	AuditDays     int
	SecurityDays  int
	// ScratchpadArchiveDays bounds the forensic scratchpad archive (retention.scratchpad_archive_days).
	ScratchpadArchiveDays int
	// Memory holds the memory lifecycle thresholds (memory.retention). nil = the built-in defaults,
	// so a zero-value policy keeps the pre-KOP-286 behaviour.
	Memory *core.MemoryRetentionConfig
}

// RunHygiene runs the operator-grade memory/state hygiene repairs as a single
// pipeline: orphan react-trace cleanup, false capability-denial quarantine,
// inactive derived-row pruning, quarantine retention, and the aged-session reap. It
// lives in the db layer so `mechanic --repair` can route it through the running daemon
// (its own connection) instead of opening the live database from a second process.
func (s *Store) RunHygiene(ctx context.Context, policy RetentionPolicy, now time.Time) (HygieneReport, error) {
	retentionDays := policy.QuarantineDays
	memoryRetention := core.DefaultMemoryRetention()
	if policy.Memory != nil {
		memoryRetention = *policy.Memory
	}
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
	if r.AgedCalendarRefsRemoved, err = s.repairAgedCalendarRefs(ctx, retentionDays, now); err != nil {
		return r, err
	}
	if r.ColdMemoryDemoted, err = s.repairColdMemory(ctx, memoryRetention, now); err != nil {
		return r, err
	}
	if r.AgedStaleMemoryRemoved, err = s.repairAgedStaleMemory(ctx, memoryRetention, now); err != nil {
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
	// Immediately after the expiry pass that produces its inputs: expiry only MARKS a
	// session, and until this reap existed nothing ever deleted one, so the whole session
	// cascade had no age trigger and grew forever (the 2026-06-26 1.29GB stall).
	if r.AgedExpiredSessionsReaped, err = s.repairAgedExpiredSessions(ctx, policy.SessionDays, now); err != nil {
		return r, err
	}
	// The standalone age-bounded tables: no parent lifecycle reclaims these, so without their
	// declared rules they grow forever regardless of the session reap above.
	if r.AgedTelemetryRemoved, err = s.repairAgedTelemetry(ctx, policy.QuarantineDays, now); err != nil {
		return r, err
	}
	if r.CurationPayloadsCleared, err = s.clearAgedCurationPayloads(ctx, policy.QuarantineDays, now); err != nil {
		return r, err
	}
	// The compliance-governed classes (money/authority/security) on the user own windows.
	if r.AgedUserDecidedRemoved, err = s.repairAgedUserDecided(ctx, policy, now); err != nil {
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
