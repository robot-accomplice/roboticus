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
	"actuation_ledger",
	"agency_evaluations",
	"agent_delegation_outcomes",
	"consolidation_log",
	"discovered_agents",
	"episode_mechanics",
	"heartbeat_task_results",
	"mail_messages",
	"metric_snapshots",
	"os_personality_history",
	"revenue_feedback",
	"revenue_opportunities",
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

	// mail_outbox has its own rule because it is the one age-bounded table with rows that must NOT be
	// pruned by age. A dedup claim is useful only while a resend of that message is still possible,
	// so the row is pure growth once no retry chain can fire (one per email the agent has ever sent).
	// But an 'unknown' outcome is a send whose delivery nobody can vouch for, waiting for a human to
	// resolve it (KOP-326). Pruning it by age would delete the only record that the send was
	// ambiguous. COALESCE keeps rows written before the outcome column (NULL) prunable.
	n, err := s.pruneByRetentionRule(ctx, retentionRule{
		Tables:           []string{"mail_outbox"},
		CutoffColumn:     "created_at",
		ExtraWhere:       "COALESCE(outcome, '') <> ?",
		ExtraWhereArgs:   []any{MailOutcomeUnknown},
		MinRetentionDays: turnDiagnosticRetentionMinDays,
	}, retentionDays, now)
	total += n
	if err != nil {
		return total, err
	}

	// hygiene_log stamps sweep_at, not created_at, so it needs its own rule — and it is exactly
	// the table a created_at-keyed prune (or the created_at-keyed enumeration test) skips
	// silently. cutoffColumnFor records the departure; this consumes it.
	n, err = s.pruneByRetentionRule(ctx, retentionRule{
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
		Tables:        []string{tableExerciseResults},
		CutoffColumn:  "created_at",
		RetentionDays: exerciseResultRetentionDays,
	}, retentionDays, now)
	total += n
	return total, err
}

// userDecidedClass binds a compliance-governed record class to the tables it covers. The split
// mirrors the retention registry's OWN recorded reasons: an accounting floor and a forensics
// floor are different obligations, so one dial for all of them would force the strictest to
// govern every class.
type userDecidedClass struct {
	tables []string
	days   func(RetentionPolicy) int
}

// userDecidedClasses are the record classes whose lifetime is the USER's compliance decision.
//
// Every one of these tables was classified retentionUserDecided -- "the user sets the
// lifetime" -- while having no config knob and no prune anywhere in the codebase. That is
// keep-forever wearing a classification that claims a choice the user was never offered. These
// rules, plus the retention.* knobs, make the claim true.
//
// The framework does not clamp these: a window shorter than the advisory floor is honored and
// explained at config load (Config.educateRetentionWindows). Deciding how long the books or the
// authority trail live is the user's call; making sure they know what a short window costs is
// ours.
var userDecidedClasses = []userDecidedClass{
	{
		// Money. Pruning these deletes the books.
		//
		// service_requests belongs here, not in agedTelemetryTables, because it is the ONLY
		// place a payment RECEIVED is recorded: payment_tx_hash, paid_amount and
		// payment_verified_at are written by ServiceRequestsRepository.CompareAndSetStatus and
		// nowhere else (service_request_events holds the audit trail of each attempt), and the transactions table -- the one that looks like the books -- has a
		// single writer (RevenueAccountingRepository.RecordTransaction) with no production
		// caller. Deleting a service_requests row therefore destroys the sole evidence that a
		// customer paid, with no second copy to reconstruct it from. It sat under the 30-day
		// quarantine window with no status predicate, so a paid-but-unfulfilled request was
		// destroyed along with the proof of payment; the registry's own recorded intent
		// ("prune TERMINAL rows by age") was narrower than what the code did. An 85x shorter
		// clock than every other money table was a misclassification, not a decision.
		tables: []string{"transactions", "x402_payments", "inference_costs", "service_requests", "service_request_events"},
		days:   func(p RetentionPolicy) int { return p.FinancialDays },
	},
	{
		// Authority + accountability: who authorized what, what the agent decided on its own
		// (Rule 14), and what the user consented to. consent_requests/approval_requests are also
		// reclaimed with their session cascade; this bounds the ones on still-live sessions.
		// outbound_write_attempts is here because it records what an app did outside the engine.
		tables: []string{
			"rbac_audit_events", "policy_decisions", "agency_decisions", "peer_interaction_receipts",
			"skill_cli_grant_events", "approval_decision_refusals", "memory_review_queue", "inspiration_ideas", "agency_outreach", "agency_grant_requests", "agency_rule_proposals", "memory_repairs", "fact_supersession_log",
			"setting_audit", "mechanic_audit", "subagent_retirements",
			tableApprovalRequests, "consent_requests",
			"app_action_autonomy_history", "app_action_outcomes", "app_action_shadow_log",
			"outbound_write_attempts", "agency_initiative_events",
		},
		days: func(p RetentionPolicy) int { return p.AuditDays },
	},
	{
		// Security forensics.
		tables: []string{"abuse_events"},
		days:   func(p RetentionPolicy) int { return p.SecurityDays },
	},
	{
		// Expired task scratchpads kept as forensic documents. Pruning these burns the recorded
		// state a failed multi-stage run would be root-caused from, which is why the pad is
		// archived rather than deleted in the first place -- but an archive that only ever grows
		// is how state.db bloats, so the user owns the window.
		tables: []string{"scratchpad_archive"},
		days:   func(p RetentionPolicy) int { return p.ScratchpadArchiveDays },
	},
}

// repairAgedUserDecided prunes the compliance-governed classes on the user's configured windows.
// A zero window means the class default (0=auto), never "delete everything": an unset knob must
// not be readable as an instruction to wipe the books.
func (s *Store) repairAgedUserDecided(ctx context.Context, policy RetentionPolicy, now time.Time) (int64, error) {
	var total int64
	for _, class := range userDecidedClasses {
		days := class.days(policy)
		if days <= 0 {
			continue // resolved to a default by the policy builder; a 0 here prunes nothing.
		}
		// Per table, and via the registry: created_at is the convention but not universal
		// (scratchpad_archive ages from archived_at, the point its forensic life begins), and the
		// registry is already the single declarative source for that. Pruning the whole class on
		// one hardcoded column would silently read the wrong clock for any table that departs.
		for _, table := range class.tables {
			n, err := s.pruneByRetentionRule(ctx, retentionRule{
				Tables:        []string{table},
				CutoffColumn:  cutoffColumnFor(table),
				RetentionDays: days,
			}, days, now)
			total += n
			if err != nil {
				return total, err
			}
		}
	}
	return total, nil
}
