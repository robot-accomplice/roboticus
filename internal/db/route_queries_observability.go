package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// --- Pipeline Traces ---

// ListPipelineTraces returns recent pipeline traces.
func (rq *RouteQueries) ListPipelineTraces(ctx context.Context, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, turn_id, session_id, channel, total_ms, stages_json, created_at
		 FROM pipeline_traces ORDER BY created_at DESC LIMIT ?`, limit)
}

// GetPipelineTrace returns a trace by ID.
func (rq *RouteQueries) GetPipelineTrace(ctx context.Context, id string) *sql.Row {
	return rq.q.QueryRowContext(ctx,
		`SELECT id, turn_id, session_id, channel, total_ms, stages_json, created_at
		 FROM pipeline_traces WHERE id = ?`, id)
}

// --- Tool Calls ---

// ListToolCallsByTurn returns tool calls for a turn.
func (rq *RouteQueries) ListToolCallsByTurn(ctx context.Context, turnID string) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, turn_id, tool_name, arguments_json, output, status, duration_ms, created_at
		 FROM tool_calls WHERE turn_id = ? ORDER BY created_at ASC`, turnID)
}

// --- Turn Diagnostics: Assembled Prompt Capture ---

// GetTurnAssembledPrompt returns the bounded assembled-prompt capture
// (request_messages_json) recorded for a single turn. The column may be NULL for
// turns recorded before the capture existed; callers should COALESCE/handle empty
// at the read site rather than treating it as an error.
func (rq *RouteQueries) GetTurnAssembledPrompt(ctx context.Context, turnID string) *sql.Row {
	return rq.q.QueryRowContext(ctx,
		`SELECT COALESCE(request_messages_json, '')
		 FROM turn_diagnostics WHERE turn_id = ?`, turnID)
}

// ListSessionAssembledPrompts returns the most-recent N turns of a session with
// their assembled-prompt captures, newest first. Used to walk a session's recent
// turns when the operator does not have a specific turn_id in hand.
func (rq *RouteQueries) ListSessionAssembledPrompts(ctx context.Context, sessionID string, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT turn_id, created_at, COALESCE(request_messages_json, '')
		 FROM turn_diagnostics WHERE session_id = ?
		 ORDER BY created_at DESC LIMIT ?`, sessionID, limit)
}

// --- Cron Jobs ---

// ListCronJobs returns all cron jobs.
func (rq *RouteQueries) ListCronJobs(ctx context.Context) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, name, description, enabled, schedule_kind, schedule_expr,
		        schedule_every_ms, agent_id, payload_json, last_run_at, last_status, next_run_at,
		        COALESCE(delivery_mode, 'none'), COALESCE(delivery_channel, ''), COALESCE(delivery_recipient, '')
		 FROM cron_jobs ORDER BY name`)
}

// GetCronJob returns a cron job by ID.
func (rq *RouteQueries) GetCronJob(ctx context.Context, id string) *sql.Row {
	return rq.q.QueryRowContext(ctx,
		`SELECT id, name, description, enabled, schedule_kind, schedule_expr, schedule_every_ms,
		        agent_id, payload_json, last_run_at, last_status, next_run_at,
		        COALESCE(delivery_mode, 'none'), COALESCE(delivery_channel, ''), COALESCE(delivery_recipient, '')
		 FROM cron_jobs WHERE id = ?`, id)
}

// GetCronJobPayload returns just the payload_json for a cron job.
func (rq *RouteQueries) GetCronJobPayload(ctx context.Context, id string) *sql.Row {
	return rq.q.QueryRowContext(ctx,
		`SELECT payload_json FROM cron_jobs WHERE id = ? AND enabled = 1`, id)
}

// ListCronRuns returns recent cron runs. Legacy installs (error, created_at) are
// converged to the canonical columns at startup by reconcileCronRunsColumns, and
// output_text is ensured on every install by ensureOptionalColumns, so this reads
// the canonical schema directly — no legacy fallback.
func (rq *RouteQueries) ListCronRuns(ctx context.Context, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, job_id, status, duration_ms, error_msg, COALESCE(output_text, ''), timestamp
		 FROM cron_runs ORDER BY timestamp DESC LIMIT ?`, limit)
}

// --- Delegation Outcomes ---

// ListDelegationOutcomes returns recent delegation outcomes.
func (rq *RouteQueries) ListDelegationOutcomes(ctx context.Context, limit int) (*sql.Rows, error) {
	cols, err := rq.tableColumns(ctx, "delegation_outcomes")
	if err != nil {
		return nil, err
	}
	durationExpr := optionalColumnExpr(cols, "duration_ms", "0")
	qualityExpr := optionalColumnExpr(cols, "quality_score", "NULL")
	return rq.q.QueryContext(ctx,
		fmt.Sprintf(`SELECT id, session_id, turn_id, task_description, assigned_agents_json,
		        pattern, %s, success, %s, created_at
		 FROM delegation_outcomes ORDER BY created_at DESC LIMIT ?`, durationExpr, qualityExpr), limit)
}

// --- Model Selection Events ---

// ListModelSelections returns recent model selection events.
func (rq *RouteQueries) ListModelSelections(ctx context.Context, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, created_at
		 FROM model_selection_events ORDER BY created_at DESC LIMIT ?`, limit)
}

// --- Abuse Events ---

// ListAbuseEvents returns recent abuse events.
func (rq *RouteQueries) ListAbuseEvents(ctx context.Context, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, event_type, severity, source, details, created_at
		 FROM abuse_events ORDER BY created_at DESC LIMIT ?`, limit)
}

// --- Turn Feedback ---

// ListTurnFeedback returns recent turn feedback.
func (rq *RouteQueries) ListTurnFeedback(ctx context.Context, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, turn_id, session_id, grade, comment, created_at
		 FROM turn_feedback ORDER BY created_at DESC LIMIT ?`, limit)
}

// --- Observability ---

// ListRecentTransactions returns recent inference costs for the transaction log.
func (rq *RouteQueries) ListRecentTransactions(ctx context.Context, hours, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, model, provider, tokens_in, tokens_out, cost, latency_ms, quality_score, escalation, turn_id, cached, created_at
		 FROM inference_costs
		 WHERE created_at >= datetime('now', '-' || ? || ' hours')
		 ORDER BY created_at DESC LIMIT ?`, hours, limit)
}

// --- Throttle ---

// ProviderCapacity returns capacity metrics per provider.
func (rq *RouteQueries) ProviderCapacity(ctx context.Context, hours int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT provider, COUNT(*) as calls, SUM(tokens_in + tokens_out) as total_tokens,
		        AVG(latency_ms) as avg_latency, SUM(cost) as total_cost
		 FROM inference_costs
		 WHERE created_at >= datetime('now', '-' || ? || ' hours')
		 GROUP BY provider ORDER BY calls DESC`, hours)
}

// AbuseSummary returns total abuse event count in a time window.
func (rq *RouteQueries) AbuseSummary(ctx context.Context, offset string) (int64, error) {
	var count int64
	err := rq.q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM abuse_events
		 WHERE created_at >= datetime('now', ? || ' hours')`, offset).Scan(&count)
	return count, err
}

// AbuseByType returns abuse events grouped by signal type.
func (rq *RouteQueries) AbuseByType(ctx context.Context, offset string) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT signal_type, COUNT(*), COALESCE(AVG(score), 0)
		 FROM abuse_events
		 WHERE created_at >= datetime('now', ? || ' hours')
		 GROUP BY signal_type ORDER BY COUNT(*) DESC`, offset)
}

// AbuseByActor returns abuse events grouped by actor.
func (rq *RouteQueries) AbuseByActor(ctx context.Context, offset string) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT actor_id, COUNT(*), COALESCE(SUM(score), 0), MAX(action_taken)
		 FROM abuse_events
		 WHERE created_at >= datetime('now', ? || ' hours')
		 GROUP BY actor_id ORDER BY SUM(score) DESC LIMIT 10`, offset)
}

// RateLimitCurrent returns active slowdown and quarantine penalty counts.
func (rq *RouteQueries) RateLimitCurrent(ctx context.Context) (slowdown, quarantine int64, err error) {
	err = rq.q.QueryRowContext(ctx,
		`SELECT
		   COALESCE(SUM(CASE WHEN action_taken = 'slowdown' THEN 1 ELSE 0 END), 0),
		   COALESCE(SUM(CASE WHEN action_taken = 'quarantine' THEN 1 ELSE 0 END), 0)
		 FROM abuse_events
		 WHERE created_at >= datetime('now', '-5 minutes')`).Scan(&slowdown, &quarantine)
	return
}

// --- Flight Recorder ---

// ListSessionsWithFlightRecords returns sessions that have at least one react_traces record.
func (rq *RouteQueries) ListSessionsWithFlightRecords(ctx context.Context, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT s.id, s.agent_id, s.scope_key, s.status, s.nickname, s.created_at, s.updated_at,
		        COALESCE(COUNT(t.id), 0) AS turn_count,
		        (SELECT COUNT(*) FROM session_messages sm WHERE sm.session_id = s.id) AS message_count,
		        (SELECT COUNT(*) FROM pipeline_traces pt WHERE pt.session_id = s.id) AS trace_count,
		        (SELECT COUNT(*)
		           FROM context_snapshots cs
		           JOIN turns st ON st.id = cs.turn_id
		          WHERE st.session_id = s.id) AS snapshot_count,
		        COALESCE(SUM(COALESCE(t.tokens_in, 0) + COALESCE(t.tokens_out, 0)), 0) AS total_tokens,
		        COALESCE(SUM(COALESCE(t.cost, 0)), 0) AS total_cost,
		        MAX(
		          COALESCE(s.updated_at, s.created_at),
		          COALESCE((SELECT MAX(sm.created_at) FROM session_messages sm WHERE sm.session_id = s.id), s.created_at),
		          COALESCE((SELECT MAX(st.created_at) FROM turns st WHERE st.session_id = s.id), s.created_at),
		          COALESCE((SELECT MAX(pt.created_at) FROM pipeline_traces pt WHERE pt.session_id = s.id), s.created_at)
		        ) AS last_activity_at
		 FROM sessions s
		 LEFT JOIN turns t ON t.session_id = s.id
		 WHERE EXISTS (
		     SELECT 1 FROM react_traces rt
		     JOIN pipeline_traces pt ON pt.id = rt.pipeline_trace_id
		     WHERE pt.session_id = s.id
		 ) OR EXISTS (
		     SELECT 1 FROM pipeline_traces pt
		     WHERE pt.session_id = s.id
		       AND COALESCE(pt.react_trace_json, '') NOT IN ('', '{}', 'null')
		 )
		 GROUP BY s.id, s.agent_id, s.scope_key, s.status, s.nickname, s.created_at, s.updated_at
		 ORDER BY s.created_at DESC LIMIT ?`, limit)
}

// --- Traces ---

// ListTracesSimple returns traces with fewer columns for the trace list.
func (rq *RouteQueries) ListTracesSimple(ctx context.Context, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, turn_id, session_id, channel, total_ms, stages_json, created_at
		 FROM pipeline_traces ORDER BY created_at DESC LIMIT ?`, limit)
}

// GetTraceByTurnID returns a pipeline trace by turn_id.
func (rq *RouteQueries) GetTraceByTurnID(ctx context.Context, turnID string) *sql.Row {
	return rq.q.QueryRowContext(ctx,
		`SELECT id, turn_id, channel, total_ms, stages_json, created_at
		 FROM pipeline_traces WHERE turn_id = ? LIMIT 1`, turnID)
}

// GetReactTraceByTurnID returns a ReAct trace by joining through pipeline_traces.
func (rq *RouteQueries) GetReactTraceByTurnID(ctx context.Context, turnID string) *sql.Row {
	return rq.q.QueryRowContext(ctx,
		`SELECT id, pipeline_trace_id, react_json, created_at
		   FROM (
		     SELECT rt.id, rt.pipeline_trace_id, rt.react_json, rt.created_at, 0 AS priority
		       FROM react_traces rt
		       JOIN pipeline_traces pt ON pt.id = rt.pipeline_trace_id
		      WHERE pt.turn_id = ?
		     UNION ALL
		     SELECT pt.id || '-react-sidecar', pt.id, COALESCE(pt.react_trace_json, '{}'), pt.created_at, 1 AS priority
		       FROM pipeline_traces pt
		      WHERE pt.turn_id = ?
		        AND COALESCE(pt.react_trace_json, '') NOT IN ('', '{}', 'null')
		   )
		  ORDER BY priority LIMIT 1`, turnID, turnID)
}

// GetTraceByIDOrTurnID returns a pipeline trace by either id or turn_id.
func (rq *RouteQueries) GetTraceByIDOrTurnID(ctx context.Context, id string) *sql.Row {
	return rq.q.QueryRowContext(ctx,
		`SELECT id, turn_id, channel, total_ms, stages_json, created_at
		 FROM pipeline_traces WHERE id = ? OR turn_id = ? LIMIT 1`, id, id)
}

// ListObservabilityTracesPage returns traces with full detail and pagination.
func (rq *RouteQueries) ListObservabilityTracesPage(ctx context.Context, limit, offset int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT pt.id, pt.turn_id, pt.session_id, pt.channel, pt.total_ms, pt.stages_json, pt.created_at,
		        CASE WHEN td.turn_id IS NOT NULL THEN 1 ELSE 0 END AS has_diagnostics
		   FROM pipeline_traces pt
		   LEFT JOIN turn_diagnostics td ON td.turn_id = pt.turn_id
		  ORDER BY pt.created_at DESC LIMIT ? OFFSET ?`, limit, offset)
}

// CountPipelineTraces returns the total number of pipeline traces.
func (rq *RouteQueries) CountPipelineTraces(ctx context.Context) (int64, error) {
	var count int64
	err := rq.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM pipeline_traces`).Scan(&count)
	return count, err
}

// ListDelegationOutcomesDetailed returns subagent delegation outcomes for the
// Observability → Delegation view. It reads agent_delegation_outcomes — the table the
// orchestration path actually writes (parent_task_id, subagent_id, status, result_summary,
// duration) — NOT the legacy pipeline delegation_outcomes (migration 015), which the
// orchestrator never populated, so this view sat empty while real delegations accrued in
// the 025-era table. Columns are aliased to the snapshot shape the consumer already scans:
// the subagent is the single assigned agent (json_array), success means status='completed',
// and pattern carries the raw status so the UI can tell planned/running from completed/failed.
func (rq *RouteQueries) ListDelegationOutcomesDetailed(ctx context.Context, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id,
		        COALESCE(parent_task_id, '')                                       AS turn_id,
		        ''                                                                  AS session_id,
		        COALESCE(NULLIF(result_summary, ''), NULLIF(error_message, ''), status) AS task_description,
		        1                                                                   AS subtask_count,
		        status                                                              AS pattern,
		        json_array(subagent_id)                                             AS assigned_agents_json,
		        COALESCE(duration_ms, 0)                                            AS duration_ms,
		        CASE WHEN status = 'completed' THEN 1 ELSE 0 END                    AS success,
		        NULL                                                                AS quality_score,
		        created_at
		 FROM agent_delegation_outcomes ORDER BY created_at DESC LIMIT ?`, limit)
}

// DelegationTotals returns aggregate delegation stats from agent_delegation_outcomes
// (successful = status 'completed').
func (rq *RouteQueries) DelegationTotals(ctx context.Context) (total, successful int64, avgDuration float64, err error) {
	err = rq.q.QueryRowContext(ctx,
		`SELECT COUNT(*),
		        COALESCE(SUM(CASE WHEN status = 'completed' THEN 1 ELSE 0 END), 0),
		        COALESCE(AVG(COALESCE(duration_ms, 0)), 0)
		 FROM agent_delegation_outcomes`).Scan(&total, &successful, &avgDuration)
	return
}

// DelegationAvgQuality has no source: agent_delegation_outcomes records a status outcome,
// not a graded quality score, so there is no average to report (0, honestly, not invented).
func (rq *RouteQueries) DelegationAvgQuality(ctx context.Context) (float64, error) {
	return 0, nil
}

// AgentDelegationStats holds per-agent delegation success rates.
type AgentDelegationStats struct {
	AgentName   string
	Total       int64
	Successful  int64
	SuccessRate float64
	AvgDuration float64
}

// PerAgentDelegationStats computes per-subagent success rates from
// agent_delegation_outcomes (one row per delegation; success = status 'completed').
func (rq *RouteQueries) PerAgentDelegationStats(ctx context.Context) ([]AgentDelegationStats, error) {
	rows, err := rq.q.QueryContext(ctx,
		`SELECT subagent_id AS agent_name,
			COUNT(*) AS total,
			COALESCE(SUM(CASE WHEN status = 'completed' THEN 1 ELSE 0 END), 0) AS successful,
			CASE WHEN COUNT(*) > 0 THEN CAST(SUM(CASE WHEN status = 'completed' THEN 1 ELSE 0 END) AS REAL) / COUNT(*) ELSE 0 END AS success_rate,
			COALESCE(AVG(COALESCE(duration_ms, 0)), 0) AS avg_duration
		 FROM agent_delegation_outcomes
		 GROUP BY subagent_id
		 ORDER BY total DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var result []AgentDelegationStats
	for rows.Next() {
		var s AgentDelegationStats
		if err := rows.Scan(&s.AgentName, &s.Total, &s.Successful, &s.SuccessRate, &s.AvgDuration); err != nil {
			return nil, err
		}
		result = append(result, s)
	}
	return result, rows.Err()
}

func (rq *RouteQueries) tableColumns(ctx context.Context, table string) (map[string]bool, error) {
	if !safeSQLiteIdentifier(table) {
		return nil, fmt.Errorf("unsafe table identifier %q", table)
	}
	rows, err := rq.q.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultValue, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

func optionalColumnExpr(cols map[string]bool, col, fallback string) string {
	if cols[col] {
		return col
	}
	return fallback
}

func safeSQLiteIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return !strings.HasPrefix(s, "sqlite_")
}

// --- Policy / Audit ---

// ListPolicyDecisions returns policy decisions for a turn.
func (rq *RouteQueries) ListPolicyDecisions(ctx context.Context, turnID string) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, turn_id, tool_name, decision, rule_name, reason, created_at
		 FROM policy_decisions WHERE turn_id = ? ORDER BY created_at`, turnID)
}

// ListToolCallsForAudit returns tool calls for audit display.
func (rq *RouteQueries) ListToolCallsForAudit(ctx context.Context, turnID string) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, tool_name, input, output, status, duration_ms, created_at
		 FROM tool_calls WHERE turn_id = ? ORDER BY created_at`, turnID)
}
