package db

import (
	"context"
	"time"
)

// hygiene_retention_age_rules.go — the declarative age-prunes that make retentionAgeBounded mean
// something. Split from hygiene_recurring.go by responsibility (~500-line cap).
//
// WHY this file exists: 26 of the 31 tables classified retentionAgeBounded were pruned by
// NOTHING. The registry said "prune by age", the enumeration test went green on the
// classification, and the rows grew forever — the shape of the 2026-06-26 1.29GB startup stall.
// The session family got its reaper (repairAgedExpiredSessions); these are the standalone tables
// that answer to no parent lifecycle, so each needs its own declared rule.
//
// Every rule here is enforced by TestRetention_EveryAgeBoundedTableIsActuallyReclaimed, which
// proves reclamation by inserting an aged row and checking it is gone after a real hygiene run.
// A rule that stops working fails that test; it cannot rot quietly the way a comment can.

// exerciseResultRetentionDays keeps raw model-exercise/benchmark rows far longer than operational
// telemetry: the registry's recorded intent is to prune them "generously", because they are the
// raw evidence behind scorecard aggregates and a model comparison spanning several months is a
// legitimate read. Six months is generous while still bounded.
const exerciseResultRetentionDays = 180

// agedTelemetryTables are append-only telemetry/diagnostic/operational records whose usefulness
// is bounded by an RCA or operational window. Past the retention window a row answers no question
// anyone is still asking, so it is pruned on the operator's configurable window with the same
// floor the other diagnostics prunes use.
//
// Rows here are pruned REGARDLESS of any status column, and that is deliberate rather than lazy:
// these tables carry free-form TEXT status with no CHECK constraint, so a terminal-state list
// would be a guess that either deletes live work or (more likely) silently prunes nothing. Age is
// the honest predicate the codebase already trusts — repairStaleDeadTasks prunes PENDING tasks at
// 14 days on exactly this reasoning: past the window, a row is finished or abandoned, and its
// status string does not change that.
// ORDER IS LOAD-BEARING: pruneByRetentionRule deletes in slice order and foreign_keys=ON, so a
// child must precede its parent. task_steps REFERENCES agent_tasks(id), so agent_tasks first
// fails the whole hygiene pass with FK error 787. Enumerating this set's FKs shows that pair is
// the only such edge today; keep any new child above its parent.
var agedTelemetryTables = []string{
	"task_steps", // child of agent_tasks — must precede it
	"agent_tasks",
	"agency_evaluations",
	"agent_delegation_outcomes",
	"consolidation_log",
	"discovered_agents",
	"heartbeat_task_results",
	"metric_snapshots",
	"os_personality_history",
	"revenue_feedback",
	"revenue_opportunities",
	"service_requests",
	"shadow_routing_predictions",
	"task_events",
	"tasks",
}

// repairAgedTelemetry prunes the standalone age-bounded tables that no parent lifecycle reclaims.
//
// tasks and task_steps appear here despite repairStaleDeadTasks already existing: that rule prunes
// only `source = <one source> AND status = 'pending'`, so a COMPLETED task — or a pending one from
// any other source — was never reclaimed at all. The narrow rule made the table look covered while
// most of it grew unbounded. This is the general bound; repairStaleDeadTasks remains as the
// tighter 14-day sweep for the known-dead pending case.
func (s *Store) repairAgedTelemetry(ctx context.Context, retentionDays int, now time.Time) (int64, error) {
	total, err := s.pruneByRetentionRule(ctx, retentionRule{
		Tables:           agedTelemetryTables,
		CutoffColumn:     "created_at",
		MinRetentionDays: turnDiagnosticRetentionMinDays,
	}, retentionDays, now)
	if err != nil {
		return total, err
	}

	// hygiene_log stamps sweep_at, not created_at, so it needs its own rule — and it is exactly
	// the table a created_at-keyed prune (or the created_at-keyed enumeration test) skips
	// silently. cutoffColumnFor records the departure; this consumes it.
	n, err := s.pruneByRetentionRule(ctx, retentionRule{
		Tables:           []string{"hygiene_log"},
		CutoffColumn:     cutoffColumnFor("hygiene_log"),
		MinRetentionDays: turnDiagnosticRetentionMinDays,
	}, retentionDays, now)
	total += n
	if err != nil {
		return total, err
	}

	// exercise_results: raw benchmark rows, kept generously (see the constant).
	n, err = s.pruneByRetentionRule(ctx, retentionRule{
		Tables:        []string{"exercise_results"},
		CutoffColumn:  "created_at",
		RetentionDays: exerciseResultRetentionDays,
	}, retentionDays, now)
	total += n
	return total, err
}
