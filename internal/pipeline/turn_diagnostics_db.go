package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
	"kopos/internal/db"
)

func (p *Pipeline) appendTurnDiagnosticEvent(ctx context.Context, turnID, eventType, status, operatorSummary, userSummary string, details map[string]any) {
	if p.store == nil || strings.TrimSpace(turnID) == "" {
		return
	}
	persistCtx, cancel := p.persistenceContext()
	persistCtx = core.WithDBWriter(persistCtx, core.DBWriterDiagnostics) // per-subsystem writer contention accounting
	defer cancel()

	var atMs int64
	err := p.store.QueryRowContext(persistCtx,
		`SELECT COALESCE(total_ms, 0)
		   FROM turn_diagnostics
		  WHERE turn_id = ?
		  LIMIT 1`,
		turnID,
	).Scan(&atMs)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Debug().Err(err).Str("turn", turnID).Str("event_type", eventType).Msg("failed to load turn diagnostics summary for append")
		}
		return
	}

	var nextSeq int
	if err := p.store.QueryRowContext(persistCtx,
		`SELECT COALESCE(MAX(seq), 0) + 1
		   FROM turn_diagnostic_events
		  WHERE turn_id = ?`,
		turnID,
	).Scan(&nextSeq); err != nil {
		log.Debug().Err(err).Str("turn", turnID).Str("event_type", eventType).Msg("failed to compute next diagnostic sequence")
		return
	}

	var lastAtMs sql.NullInt64
	if err := p.store.QueryRowContext(persistCtx,
		`SELECT MAX(at_ms)
		   FROM turn_diagnostic_events
		  WHERE turn_id = ?`,
		turnID,
	).Scan(&lastAtMs); err == nil && lastAtMs.Valid && lastAtMs.Int64 >= atMs {
		atMs = lastAtMs.Int64 + 1
	}

	detailsJSON := ""
	if len(details) > 0 {
		if buf, err := json.Marshal(details); err == nil {
			detailsJSON = string(buf)
		}
	}

	if _, err := p.store.ExecContext(persistCtx,
		`INSERT INTO turn_diagnostic_events (
			id, turn_id, seq, event_type, at_ms, duration_ms, parent_event_id, status,
			operator_summary, user_summary, details_json
		) VALUES (?, ?, ?, ?, ?, 0, '', ?, ?, ?, ?)`,
		db.NewID(), turnID, nextSeq, eventType, atMs, status, operatorSummary, userSummary, detailsJSON,
	); err != nil {
		log.Debug().Err(err).Str("turn", turnID).Str("event_type", eventType).Msg("failed to append turn diagnostic event")
	}
}

// foldRateLimitObservation attaches the turn's provider rate-limit observation to the
// recorder, consulting the balance probe on a context of its own.
//
// Separated from storeTurnDiagnostics so the network call is bounded independently of the
// database write, and so a test can drive a deliberately slow probe without an llm.Service.
func (p *Pipeline) foldRateLimitObservation(dr *TurnDiagnosticsRecorder, probe func(context.Context, string) *bool) {
	collector := dr.RateLimitCollector()
	if collector == nil {
		return
	}
	probeCtx, cancel := context.WithTimeout(context.Background(), balanceProbeBudget)
	defer cancel()
	obs := collector.ObservationWithAttribution(probeCtx, probe)
	if obs == nil {
		return
	}
	if encoded, marshalErr := json.Marshal(obs); marshalErr == nil {
		dr.NoteRateLimitJSON(string(encoded))
	}
}

func (p *Pipeline) storeTurnDiagnostics(ctx context.Context, dr *TurnDiagnosticsRecorder) {
	if p.store == nil || dr == nil {
		return
	}
	// Fold the provider rate-limit observation in BEFORE the dirty gate. It is new
	// information about the turn, so it must be able to make the record dirty; computing
	// it after SnapshotForFlush meant a clean recorder discarded it unwritten (KOP-191 (#439)).
	//
	// It also runs BEFORE the persistence context is created, on its own budget. Folding may
	// make an external HTTP call (the balance probe), and on the write's budget a hanging
	// balance endpoint consumed all of it: the following SELECT then failed on deadline, and
	// because SnapshotForFlush had already drained the events they were never retried. The
	// whole diagnostics record was lost on the failure path, which is the only path it exists
	// for. The clock that bounds the database write must start after the network call.
	p.foldRateLimitObservation(dr, p.balanceProbe)

	persistCtx, cancel := p.persistenceContext()
	persistCtx = core.WithDBWriter(persistCtx, core.DBWriterDiagnostics) // per-subsystem writer contention accounting
	defer cancel()

	summary, events, ok := dr.SnapshotForFlush("")
	if !ok {
		return
	}
	if summary.TurnID == "" {
		return
	}
	if summary.Status == "" {
		summary.Status = finalTurnStatus(summary, events)
	}
	summary = DeriveInterpretiveDiagnosticsSummary(summary, events)

	var existingID string
	err := p.store.QueryRowContext(persistCtx,
		`SELECT id FROM turn_diagnostics WHERE turn_id = ? LIMIT 1`,
		summary.TurnID,
	).Scan(&existingID)
	switch {
	case err == nil:
		_, err = p.store.ExecContext(persistCtx,
			`UPDATE turn_diagnostics SET
				session_id = ?, channel = ?, status = ?, final_model = ?, final_provider = ?, total_ms = ?,
				inference_attempts = ?, total_inference_ms = ?, max_attempt_ms = ?, tool_ms = ?, framework_stage_ms = ?, residual_ms = ?, prompt_tokens_total = ?, decode_tokens_total = ?, fallback_count = ?, tool_call_count = ?, guard_retry_count = ?, replay_suppression_count = ?,
				request_messages = ?, request_messages_json = ?, request_tools = ?, request_approx_tokens = ?,
				request_tool_schema_tokens = ?, request_assembled_tokens = ?, request_tool_schemas_json = ?, provider_rate_limit_json = ?, context_pressure = ?, resource_pressure = ?,
				resource_snapshot_json = ?, primary_diagnosis = ?, diagnosis_confidence = ?, user_narrative = ?, operator_narrative = ?, recommendations_json = ?
			WHERE turn_id = ?`,
			summary.SessionID, summary.Channel, summary.Status, summary.FinalModel, summary.FinalProvider, summary.TotalMs,
			summary.InferenceAttempts, summary.TotalInferenceMs, summary.MaxAttemptMs, summary.ToolMs, summary.FrameworkStageMs, summary.ResidualMs, summary.PromptTokensTotal, summary.DecodeTokensTotal, summary.FallbackCount, summary.ToolCallCount, summary.GuardRetryCount, summary.ReplaySuppressionCount,
			summary.RequestMessages, summary.RequestMessagesJSON, summary.RequestTools, summary.RequestApproxTokens,
			summary.RequestToolSchemaTokens, summary.RequestAssembledTokens, summary.RequestToolSchemasJSON, summary.ProviderRateLimitJSON, summary.ContextPressure, summary.ResourcePressure,
			summary.ResourceSnapshotJSON, summary.PrimaryDiagnosis, summary.DiagnosisConfidence, summary.UserNarrative, summary.OperatorNarrative, summary.RecommendationsJSON,
			summary.TurnID,
		)
	case errors.Is(err, sql.ErrNoRows):
		_, err = p.store.ExecContext(persistCtx,
			`INSERT INTO turn_diagnostics (
				id, turn_id, session_id, channel, status, final_model, final_provider, total_ms,
				inference_attempts, total_inference_ms, max_attempt_ms, tool_ms, framework_stage_ms, residual_ms, prompt_tokens_total, decode_tokens_total, fallback_count, tool_call_count, guard_retry_count, replay_suppression_count,
				request_messages, request_messages_json, request_tools, request_approx_tokens,
				request_tool_schema_tokens, request_assembled_tokens, request_tool_schemas_json, provider_rate_limit_json, context_pressure, resource_pressure,
				resource_snapshot_json, primary_diagnosis, diagnosis_confidence, user_narrative, operator_narrative, recommendations_json
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			db.NewID(), summary.TurnID, summary.SessionID, summary.Channel, summary.Status,
			summary.FinalModel, summary.FinalProvider, summary.TotalMs, summary.InferenceAttempts,
			summary.TotalInferenceMs, summary.MaxAttemptMs, summary.ToolMs, summary.FrameworkStageMs, summary.ResidualMs, summary.PromptTokensTotal, summary.DecodeTokensTotal,
			summary.FallbackCount, summary.ToolCallCount, summary.GuardRetryCount, summary.ReplaySuppressionCount,
			summary.RequestMessages, summary.RequestMessagesJSON, summary.RequestTools, summary.RequestApproxTokens,
			summary.RequestToolSchemaTokens, summary.RequestAssembledTokens, summary.RequestToolSchemasJSON, summary.ProviderRateLimitJSON, summary.ContextPressure,
			summary.ResourcePressure, summary.ResourceSnapshotJSON, summary.PrimaryDiagnosis, summary.DiagnosisConfidence,
			summary.UserNarrative, summary.OperatorNarrative, summary.RecommendationsJSON,
		)
	default:
		// leave err as-is
	}
	if err != nil {
		log.Warn().Err(err).Str("turn", summary.TurnID).Msg("failed to store turn diagnostics summary")
		return
	}

	for _, ev := range events {
		detailsJSON := ""
		if len(ev.Details) > 0 {
			if buf, err := json.Marshal(ev.Details); err == nil {
				detailsJSON = string(buf)
			}
		}
		_, err := p.store.ExecContext(persistCtx,
			`INSERT INTO turn_diagnostic_events (
				id, turn_id, seq, event_type, at_ms, duration_ms, parent_event_id, status,
				operator_summary, user_summary, details_json
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ev.EventID, ev.TurnID, ev.Seq, ev.Type, ev.AtMs, ev.DurationMs, ev.ParentEventID,
			ev.Status, ev.OperatorSummary, ev.UserSummary, detailsJSON,
		)
		if err != nil {
			log.Warn().Err(err).Str("turn", summary.TurnID).Str("event_type", ev.Type).Msg("failed to store turn diagnostics event")
			return
		}
	}
}
