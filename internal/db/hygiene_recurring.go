// hygiene_recurring.go — Mechanic DB-hygiene cleanup passes for recurring
// detritus SOURCES (v1.3.0). These complement the source-side fixes that stop
// new detritus from forming:
//
//   - repairOrphanedSessionRows: dependents whose session_id no longer resolves
//     to a parent session. The source fix is deleteSessionCascade (repository.go)
//     deleting every session-scoped dependent; this pass heals instances that
//     accreted orphans before the cascade covered those tables.
//   - repairStaleDeadTasks: abandoned pending orchestration tasks past a
//     retention bound. The source fix is CreateWorkflow idempotency
//     (subagent_orchestration_repo.go) refusing to mint a duplicate open task for
//     the same logical work; this pass removes the dead pending rows a prior
//     non-idempotent creator already accreted.
//
// Both passes are set-based (no correlated per-row scans), short-write, and
// conservative: an orphan is only a row whose non-empty session_id has no parent
// session, and a stale task is only an old pending orchestration task.

package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/core"
)

// sessionScopedOrphanTables are the dependent tables keyed by a non-empty
// session_id that the cascade may have missed on instances upgraded before the
// cascade covered them. Each row whose session_id does not resolve to a parent
// session is an orphan. Tables whose session_id column defaults to ” carry that
// sentinel for "no session"; the sweep excludes the empty string so it never
// treats a deliberately-session-less row as an orphan.
//
// working_memory is deliberately NOT in this list: it holds the agent's
// executive scratch state (unresolved_question/plan/stopping_criteria) whose
// session_id is provenance, not ownership. That state legitimately outlives the
// session that spawned it, so its lifecycle is owned by
// repairAgencyChurnArtifacts (attempt-budget exhaustion), not by session
// existence.
var sessionScopedOrphanTables = []string{
	tableTurnDiagnostics,
	"model_selection_events",
	tableApprovalRequests,
	"session_model_performance",
}

// staleDeadTaskRetentionDays bounds how long an abandoned pending orchestration
// task may linger before the mechanic removes it. Mirrors the agency
// exhausted-attempt cleanup intent: a creator that never advanced the task past
// 'pending' within this window has abandoned it. Distinct from the quarantine
// retention (which governs reversible row snapshots).
const staleDeadTaskRetentionDays = 14

// staleDeadTaskSource scopes the stale-task sweep to the orchestration creator
// that accreted the duplicate pending tasks (the 125-duplicate accretion). Other
// task sources (cron/bounty/revenue/agency) have their own lifecycles and are not
// swept here.
const staleDeadTaskSource = "orchestrate-subagents"

// repairOrphanedSessionRows deletes dependent rows whose non-empty session_id has
// no parent in sessions. Set-based per table (one anti-join DELETE each), so the
// single SQLite WAL writer is held only for the duration of each short statement.
func (s *Store) repairOrphanedSessionRows(ctx context.Context) (int64, error) {
	var removed int64
	for _, table := range sessionScopedOrphanTables {
		res, err := s.ExecContext(ctx,
			`DELETE FROM `+table+`
			  WHERE session_id IS NOT NULL
			    AND session_id != ''
			    AND session_id NOT IN (SELECT id FROM sessions)`)
		if err != nil {
			return removed, err
		}
		if n, cErr := res.RowsAffected(); cErr == nil {
			removed += n
		}
	}

	// turn_diagnostic_events is keyed by turn_id (no session_id column). A row is
	// orphaned when its turn no longer exists — the state the session cascade
	// leaves if it deleted the turns but not their event trail.
	// Find orphaned turn_ids on the read path first so healthy cycles hold the
	// serialized writer for 0ms instead of scanning all 100k+ event rows under
	// the write lock (observed 1.31s write-lock hold on Mac).
	orphanRows, err := s.QueryContext(ctx,
		`SELECT DISTINCT e.turn_id
		   FROM turn_diagnostic_events e
		   LEFT JOIN turns t ON t.id = e.turn_id
		  WHERE e.turn_id IS NOT NULL
		    AND e.turn_id != ''
		    AND t.id IS NULL
		  LIMIT 200`)
	if err != nil {
		return removed, err
	}
	var orphanTurnIDs []string
	for orphanRows.Next() {
		var tid string
		if scanErr := orphanRows.Scan(&tid); scanErr == nil && tid != "" {
			orphanTurnIDs = append(orphanTurnIDs, tid)
		}
	}
	if err := orphanRows.Err(); err != nil {
		_ = orphanRows.Close()
		return removed, err
	}
	_ = orphanRows.Close()

	for _, tid := range orphanTurnIDs {
		res, execErr := s.ExecContext(ctx, `DELETE FROM turn_diagnostic_events WHERE turn_id = ?`, tid)
		if execErr != nil {
			return removed, execErr
		}
		if n, cErr := res.RowsAffected(); cErr == nil {
			removed += n
		}
	}
	return removed, nil
}

// turnDiagnosticRetentionMinDays floors the per-turn diagnostic age cutoff so a
// misconfigured zero/negative retention can never wipe the whole trail in one
// pass: the diagnostic trail is Rule-14 RCA instrumentation, so a config slip
// degrades it to a 7-day floor rather than to nothing.
const turnDiagnosticRetentionMinDays = 7

// repairAgedTurnDiagnostics caps the per-turn diagnostic trail
// (turn_diagnostic_events) by AGE, independent of the parent turn's lifecycle.
// Before this, the table was pruned ONLY when its parent turn was orphaned
// (repairOrphanedSessionRows), so on an instance whose turns/sessions are
// retained for months the highest-volume table in the schema grew unbounded:
// 137k rows / 763MB by 2026-06-26, bloating state.db to 1.29GB. At that size a
// startup write stalled behind the single SQLite WAL writer (writeDB
// MaxOpenConns=1) and the daemon hung mid-boot — the prod outage RCA of
// 2026-06-26. The trail is telemetry that is useful for days of RCA, not for the
// life of the conversation, so it earns its own retention. Set-based single
// DELETE: the writer is held only for the one statement, and once it runs each
// heartbeat the table stays small so every subsequent pass is cheap.
func (s *Store) repairAgedTurnDiagnostics(ctx context.Context, retentionDays int, now time.Time) (int64, error) {
	return s.pruneByRetentionRule(ctx, retentionRule{
		Tables:           []string{"turn_diagnostic_events"},
		CutoffColumn:     "created_at",
		MinRetentionDays: turnDiagnosticRetentionMinDays,
	}, retentionDays, now)
}

// calendarRefRetentionMinDays floors how long a calendar reference is kept after its event
// ends. The assistant must still be able to answer "which event did I create for that proposal"
// for a meeting that happened last week, so a short configured retention must not erase the
// recent past. 30 days covers a normal review cycle.
const calendarRefRetentionMinDays = 30

// repairAgedCalendarRefs prunes calendar references whose event is long over (EA-R85, KOP-287).
// One row is written per event and updated on every change, so the table grows with the
// principal's calendar and needs its own age bound.
//
// The cutoff compares ends_at and NOT created_at. A reference is written when the event is
// booked, which may be months before it happens, so a created_at cutoff would delete the
// reference for a meeting still ahead. A NULL ends_at is never matched by the comparison, so a
// reference whose time the engine does not know is retained rather than destroyed.
func (s *Store) repairAgedCalendarRefs(ctx context.Context, retentionDays int, now time.Time) (int64, error) {
	return s.pruneByRetentionRule(ctx, retentionRule{
		Tables:           []string{"calendar_refs"},
		CutoffColumn:     cutoffColumnFor("calendar_refs"),
		MinRetentionDays: calendarRefRetentionMinDays,
	}, retentionDays, now)
}

// memoryScope is one memory table and the column an override's category matches against.
type memoryScope struct {
	table, tier, categoryColumn string
}

var memoryScopes = []memoryScope{
	{tableEpisodicMemory, "episodic", "classification"},
	{tableSemanticMemory, "semantic", "category"},
}

// forEachMemoryRule calls fn once per (table, scope) whose days value is above 0: the global
// scope (every category that has no override) and then one scope per override. A days value of 0
// disables the rule, so an overridden category stays untouched and a disabled global rule skips
// the whole table. Overrides are excluded from the global scope even when their own days is 0, which
// is what makes "0" mean "keep" rather than "fall back to the global rule". COALESCE keeps rows
// with a NULL category in the global scope instead of letting NOT IN drop them.
func forEachMemoryRule(r core.MemoryRetentionConfig, globalDays int, overrideDays func(core.MemoryRetentionOverride) int,
	fn func(table, scopeWhere string, scopeArgs []any, days int) error) error {
	for _, sc := range memoryScopes {
		overrides := r.OverridesForTier(sc.tier)
		if globalDays > 0 {
			where, args := "1=1", []any(nil)
			if len(overrides) > 0 {
				marks := strings.TrimSuffix(strings.Repeat("?,", len(overrides)), ",")
				where = "COALESCE(" + sc.categoryColumn + ", '') NOT IN (" + marks + ")"
				for _, o := range overrides {
					args = append(args, o.Category)
				}
			}
			if err := fn(sc.table, where, args, globalDays); err != nil {
				return err
			}
		}
		for _, o := range overrides {
			if days := overrideDays(o); days > 0 {
				if err := fn(sc.table, sc.categoryColumn+" = ?", []any{o.Category}, days); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// repairAgedStaleMemory prunes long-demoted (memory_state='stale') episodic and semantic
// memory past memory.retention.stale_days (45 by default), with per-category overrides. Set-based
// per table and per override; ONLY the stale tier, ONLY past the generous cutoff -- the active
// brain is untouched and the writer is held only briefly. A days value of 0 never prunes.
func (s *Store) repairAgedStaleMemory(ctx context.Context, r core.MemoryRetentionConfig, now time.Time) (int64, error) {
	// Cut on demoted_at, NOT created_at: the window is a REVERSAL window, so it runs from the
	// demotion, not from the row's birth. Cutting on created_at made it zero days wide -- every row
	// repairColdMemory demoted (90d uncontacted, so necessarily older than 45d) was deleted by this
	// call in the same sweep. demoted_at is stamped by a trigger (migration 099) so no demotion
	// path can skip it, and a NULL demoted_at is never matched, so an unstamped row is retained
	// rather than destroyed.
	var total int64
	err := forEachMemoryRule(r, r.StaleDays, r.EffectiveStaleDays,
		func(table, scopeWhere string, scopeArgs []any, days int) error {
			n, err := s.pruneByRetentionRule(ctx, retentionRule{
				Tables:         []string{table},
				CutoffColumn:   "demoted_at",
				ExtraWhere:     "memory_state = 'stale' AND " + scopeWhere,
				ExtraWhereArgs: scopeArgs,
				RetentionDays:  days,
			}, 0, now)
			total += n
			return err
		})
	return total, err
}

// coldMemoryStateReason records WHY a memory was demoted, so the stale tier stays auditable and a
// cold demotion is distinguishable from a decontamination demotion.
const coldMemoryStateReason = "cold: not recalled or reinforced within the contact window"

// repairColdMemory demotes ACTIVE episodic and semantic memory whose last contact (recall or
// reinforcement) is older than memory.retention.cold_days (90 by default, per-category
// overridable) to the 'stale' tier, so un-recalled memory ages out to make space while contacted
// memory keeps its place. Memory earns its place by CONTACT, not creation age: MarkContacted
// resets the clock on every recall/reinforcement. Last-CONTACT, never creation age:
// COALESCE(last_contacted_at, created_at) treats a never-contacted row's creation time as its
// last contact, giving new memory the full window. Set-based per table and per override; the
// writer lock is held only briefly. A days value of 0 never demotes. The stale tier is then
// hard-pruned by repairAgedStaleMemory.
func (s *Store) repairColdMemory(ctx context.Context, r core.MemoryRetentionConfig, now time.Time) (int64, error) {
	var total int64
	err := forEachMemoryRule(r, r.ColdDays, r.EffectiveColdDays,
		func(table, scopeWhere string, scopeArgs []any, days int) error {
			cutoff := now.AddDate(0, 0, -days).UTC().Format("2006-01-02 15:04:05")
			args := append([]any{coldMemoryStateReason, cutoff}, scopeArgs...)
			res, err := s.ExecContext(ctx,
				"UPDATE "+table+" SET memory_state = 'stale', state_reason = ? "+
					"WHERE memory_state = 'active' AND COALESCE(last_contacted_at, created_at) < ? AND "+scopeWhere,
				args...)
			if err != nil {
				return err
			}
			if n, cErr := res.RowsAffected(); cErr == nil {
				total += n
			}
			return nil
		})
	return total, err
}

// stuckPlannedDelegationRetentionDays bounds how long a delegation outcome may sit
// 'planned' before the mechanic heals it to a terminal state. Legitimate delegations
// transition within a turn (seconds), so anything still 'planned' after a day never
// dispatched. 1 day is comfortably past any in-flight outcome.
const stuckPlannedDelegationRetentionDays = 1

// repairStuckPlannedDelegations heals the #20 backlog: agent_delegation_outcomes rows
// left 'planned' because the orchestrate-subagents tool recorded a plan that no executor
// ever ran (prod: 524 rows / 16 days, zero errors). The source fix drives new plans to a
// terminal state immediately; this pass ages the pre-fix backlog to 'failed' with an
// honest Rule-14 reason so the delegation observability stops reporting a phantom queue.
// Set-based single UPDATE on a small table — the writer is held only briefly.
func (s *Store) repairStuckPlannedDelegations(ctx context.Context, now time.Time) (int64, error) {
	cutoff := now.AddDate(0, 0, -stuckPlannedDelegationRetentionDays).UTC().Format("2006-01-02 15:04:05")
	res, err := s.ExecContext(ctx,
		`UPDATE agent_delegation_outcomes
		    SET status = 'failed',
		        error_message = 'never dispatched: no subagent executor ran this delegation (healed by hygiene, #20)'
		  WHERE status = 'planned' AND created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// expiredSessionTTLDays bounds how long a session may sit 'active' without activity before
// the mechanic expires it. Conservative (a week) so a conversation returned to within the
// window is never disturbed; its history is retained and a fresh active session starts for the
// scope on next use (the unique-active-scope partial index).
const expiredSessionTTLDays = 7

// sessionExpiryChunkSize bounds each expiry UPDATE so the first large backlog pass never holds
// the single serialized writer (the #23 fairness directive); cheap on every pass thereafter.
const sessionExpiryChunkSize = 1000

// repairExpiredSessions transitions stale 'active' sessions to 'expired' (#1). The Go port never
// wired a session governor (the unregistered schedule.SessionGovernorTask and agent.SessionGovernor
// have since been removed as dead code), so active sessions never expired — 8896 stuck 'active' by
// 2026-06-26, which is why the count surfaces read ~8894/9920 against a 100-row page cap. This
// DB-hygiene pass is now the sole mechanism that expires stale sessions.
//
// Staleness is keyed on REAL last activity, not sessions.updated_at: updated_at is set at
// creation and only bumped on archive (never per turn/message), so an old-but-actively-used
// conversation has a frozen updated_at and an updated_at predicate would wrongly expire it,
// severing a live conversation (release-premortem blocker, 2026-06-26). Instead a session is
// expired only when it is active, was CREATED before the TTL window (so brand-new sessions are
// never expired), AND has no turn and no message inside the window — i.e. genuinely dormant. The
// NOT EXISTS probes ride idx_turns_session / idx_session_messages_session (session_id, created_at),
// so they are index lookups, not scans. Chunked set-based UPDATE: each statement expires at most
// sessionExpiryChunkSize rows so the serialized writer is released between batches.
func (s *Store) repairExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	cutoff := EpochMs(now.AddDate(0, 0, -expiredSessionTTLDays))
	var total int64
	for {
		res, err := s.ExecContext(ctx,
			`UPDATE sessions SET status = 'expired'
			  WHERE id IN (
			    SELECT s.id FROM sessions s
			     WHERE s.status = 'active'
			       AND s.created_at < ?
			       AND NOT EXISTS (SELECT 1 FROM turns t WHERE t.session_id = s.id AND t.created_at >= ?)
			       AND NOT EXISTS (SELECT 1 FROM session_messages m WHERE m.session_id = s.id AND m.created_at >= ?)
			     LIMIT ?
			  )`, cutoff, cutoff, cutoff, sessionExpiryChunkSize)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < sessionExpiryChunkSize {
			break
		}
	}
	return total, nil
}

// sessionReapChunkSize bounds how many sessions one reap pass deletes before re-querying.
// Each session's cascade is its own transaction, so this only bounds the id-selection query;
// the serialized writer is released between sessions rather than held for a whole backlog.
const sessionReapChunkSize = 100

// repairAgedExpiredSessions DELETES dormant expired sessions and their cascade, reclaiming the
// turns/session_messages/tool_calls/traces family.
//
// This closes the unbounded-growth vector behind the 2026-06-26 1.29GB startup stall. The cascade
// (deleteSessionCascade) already existed and worked, but NOTHING EVER TRIGGERED IT by age:
// repairExpiredSessions only MARKS a session 'expired' and stops, and DeleteSession fires only on
// an explicit user delete. So on any long-lived instance the entire session family accumulated
// forever while the retention registry claimed these tables were "pruned by age".
//
// Dormancy, not creation, is the basis. A session CREATED 100 days ago but active until last week
// has an ancient created_at, so reaping on created_at alone would delete a live conversation the
// moment it expired; updated_at is no help either, since it is only bumped on archive (the trap
// that produced the 2026-06-26 premortem blocker). So a session is reaped only when it was created
// before the window AND has no turn and no message inside it — genuinely dormant for the whole
// retention period. The NOT EXISTS probes ride idx_turns_session / idx_session_messages_session,
// matching repairExpiredSessions' own predicate rather than inventing a second notion of dormancy.
//
// The window is the operator's sessions.retention_days (0 = default), floored at
// SessionRetentionMinDays: this deletes the USER's conversation history, so a misconfigured
// value must degrade to a safe window rather than wipe it.
func (s *Store) repairAgedExpiredSessions(ctx context.Context, retentionDays int, now time.Time) (int64, error) {
	days := retentionDays
	if days <= 0 {
		days = core.DefaultSessionRetentionDays
	}
	if days < core.SessionRetentionMinDays {
		days = core.SessionRetentionMinDays
	}
	cutoff := EpochMs(now.AddDate(0, 0, -days))

	var total int64
	for {
		ids, err := s.dormantExpiredSessionIDs(ctx, cutoff, sessionReapChunkSize)
		if err != nil {
			return total, err
		}
		for _, id := range ids {
			// One transaction per session: a mid-cascade failure must not leave a session
			// deleted with its children orphaned, and per-session scope releases the writer
			// between sessions instead of holding it for the whole backlog.
			if err := s.InTx(ctx, func(tx *sql.Tx) error {
				return deleteSessionCascade(ctx, tx, id)
			}); err != nil {
				return total, fmt.Errorf("reap expired session %s: %w", id, err)
			}
			total++
		}
		if len(ids) < sessionReapChunkSize {
			return total, nil
		}
	}
}

// dormantExpiredSessionIDs returns up to limit expired sessions that have been dormant for the
// whole retention window (no turn and no message since the cutoff).
func (s *Store) dormantExpiredSessionIDs(ctx context.Context, cutoff int64, limit int) ([]string, error) {
	rows, err := s.QueryContext(ctx,
		`SELECT s.id FROM sessions s
		  WHERE s.status = 'expired'
		    AND s.created_at < ?
		    AND NOT EXISTS (SELECT 1 FROM turns t WHERE t.session_id = s.id AND t.created_at >= ?)
		    AND NOT EXISTS (SELECT 1 FROM session_messages m WHERE m.session_id = s.id AND m.created_at >= ?)
		  LIMIT ?`, cutoff, cutoff, cutoff, limit)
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

// repairAgedPipelineTraces caps pipeline_traces (and its react_traces children)
// by AGE, independent of the parent turn/session lifecycle. pipeline_traces is a
// sibling of turn_diagnostic_events in the same per-turn diagnostic class: before
// this it was pruned ONLY on session-cascade delete (deleteSessionCascade), so on
// an instance whose sessions are retained for months it grew unbounded just like
// turn_diagnostic_events did before its own age cap — the unbounded-growth class
// behind the 2026-06-26 startup-stall outage (state.db bloated to 1.29GB, a
// startup write stalled behind the single SQLite WAL writer). At outage time
// pipeline_traces was ~80MB. Reuses the turnDiagnosticRetentionMinDays floor: the
// trail is Rule-14 RCA telemetry useful for days, not the life of the
// conversation, so a misconfigured zero/negative retention degrades it to the
// floor rather than wiping it.
//
// react_traces references pipeline_traces(id) (NOT NULL, foreign_keys=ON), so the
// aged children MUST be deleted FIRST — deleting the parents first would trip the
// FK (and orphan the children with it off). Both DELETEs key on the PARENT's
// created_at via the same cutoff: the inner select hits idx_pipeline_traces_created
// and the react_traces match hits idx_react_traces_pipeline. Set-based, so the
// writer is held only briefly and the tables stay small thereafter.
func (s *Store) repairAgedPipelineTraces(ctx context.Context, retentionDays int, now time.Time) (reactRemoved int64, pipelineRemoved int64, err error) {
	if retentionDays < turnDiagnosticRetentionMinDays {
		retentionDays = turnDiagnosticRetentionMinDays
	}
	cutoff := now.AddDate(0, 0, -retentionDays).UTC().Format("2006-01-02 15:04:05")

	// FK-ordered: prune children of to-be-pruned parents first.
	res, err := s.ExecContext(ctx,
		`DELETE FROM react_traces
		  WHERE pipeline_trace_id IN (
		    SELECT id FROM pipeline_traces WHERE created_at < ?
		  )`, cutoff)
	if err != nil {
		return 0, 0, err
	}
	reactRemoved, _ = res.RowsAffected()

	res, err = s.ExecContext(ctx,
		`DELETE FROM pipeline_traces WHERE created_at < ?`, cutoff)
	if err != nil {
		return reactRemoved, 0, err
	}
	pipelineRemoved, _ = res.RowsAffected()
	return reactRemoved, pipelineRemoved, nil
}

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
