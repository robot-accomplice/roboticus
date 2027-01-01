package routes

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/db"
	"roboticus/internal/pipeline/turndiag"
)

// loadTurnDiagnosticEvents reads the diagnostic event trail for a turn,
// returning both the wire (map) projection and the typed events used to derive
// the interpretive summary. On a row-level read error it writes the error to w
// and returns ok=false.
func loadTurnDiagnosticEvents(ctx context.Context, store *db.Store, turnID string) (events []map[string]any, typed []turndiag.TurnDiagnosticEvent, err error) {
	eventsRows, qerr := db.NewRouteQueries(store).ListTurnDiagnosticEvents(ctx, turnID)
	if qerr != nil {
		return nil, nil, fmt.Errorf("query turn diagnostic events: %w", qerr)
	}
	defer func() { _ = eventsRows.Close() }()

	events = make([]map[string]any, 0)
	typed = make([]turndiag.TurnDiagnosticEvent, 0)
	for eventsRows.Next() {
		var (
			eventID, eventTurnID, eventType, parentEventID, eventStatus string
			operatorSummary, userSummary, detailsJSON, eventCreatedAt   string
			seq, atMs, durationMs                                       int64
		)
		if serr := eventsRows.Scan(
			&eventID, &eventTurnID, &seq, &eventType, &atMs, &durationMs,
			&parentEventID, &eventStatus, &operatorSummary, &userSummary,
			&detailsJSON, &eventCreatedAt,
		); serr != nil {
			return nil, nil, fmt.Errorf("read turn diagnostic event row: %w", serr)
		}
		var detailsMap map[string]any
		if strings.TrimSpace(detailsJSON) != "" {
			if json.Unmarshal([]byte(detailsJSON), &detailsMap) != nil {
				detailsMap = nil
			}
		}
		ev := map[string]any{
			"id":               eventID,
			"turn_id":          eventTurnID,
			"seq":              seq,
			"event_type":       eventType,
			"at_ms":            atMs,
			"duration_ms":      durationMs,
			"status":           eventStatus,
			"operator_summary": operatorSummary,
			"user_summary":     userSummary,
			"created_at":       eventCreatedAt,
		}
		if parentEventID != "" {
			ev["parent_event_id"] = parentEventID
		}
		if detailsMap != nil {
			ev["details"] = detailsMap
		}
		events = append(events, ev)
		typed = append(typed, turndiag.TurnDiagnosticEvent{
			EventID:         eventID,
			TurnID:          eventTurnID,
			Seq:             int(seq),
			Type:            eventType,
			AtMs:            atMs,
			DurationMs:      durationMs,
			ParentEventID:   parentEventID,
			Status:          eventStatus,
			OperatorSummary: operatorSummary,
			UserSummary:     userSummary,
			Details:         detailsMap,
		})
	}
	return events, typed, nil
}

// buildTurnDiagnosticsSummary derives the interpretive diagnostics summary and
// projects it (plus the raw scanned fields) into the wire map.
func buildTurnDiagnosticsSummary(s db.TurnDiagnosticsSummary, typedEvents []turndiag.TurnDiagnosticEvent) map[string]any {
	typedSummary := turndiag.TurnDiagnosticSummary{
		TurnID:                  s.TurnID,
		SessionID:               s.SessionID,
		Channel:                 s.Channel,
		Status:                  s.Status,
		FinalModel:              s.FinalModel,
		FinalProvider:           s.FinalProvider,
		TotalMs:                 s.TotalMs,
		InferenceAttempts:       int(s.InferenceAttempts),
		FallbackCount:           int(s.FallbackCount),
		ToolCallCount:           int(s.ToolCallCount),
		GuardRetryCount:         int(s.GuardRetryCount),
		ReplaySuppressionCount:  int(s.ReplaySuppressionCount),
		RequestMessages:         int(s.RequestMessages),
		RequestTools:            int(s.RequestTools),
		RequestApproxTokens:     int(s.RequestApproxTokens),
		RequestToolSchemaTokens: int(s.RequestToolSchemaTokens),
		RequestAssembledTokens:  int(s.RequestAssembledTokens),
		RequestToolSchemasJSON:  s.RequestToolSchemasJSON,
		ContextPressure:         s.ContextPressure,
		ResourcePressure:        s.ResourcePressure,
		ResourceSnapshotJSON:    s.ResourceSnapshotJSON,
		PrimaryDiagnosis:        s.PrimaryDiagnosis,
		DiagnosisConfidence:     s.DiagnosisConfidence,
		UserNarrative:           s.UserNarrative,
		OperatorNarrative:       s.OperatorNarrative,
		RecommendationsJSON:     s.RecommendationsJSON,
	}
	typedSummary = turndiag.DeriveInterpretiveDiagnosticsSummary(typedSummary, typedEvents)

	summary := map[string]any{
		"id":                 s.ID,
		"turn_id":            s.TurnID,
		"session_id":         s.SessionID,
		"channel":            s.Channel,
		"status":             s.Status,
		"final_model":        s.FinalModel,
		"final_provider":     s.FinalProvider,
		"total_ms":           s.TotalMs,
		"inference_attempts": s.InferenceAttempts,
		// KOP-209: total_ms = total_inference_ms + tool_ms + framework_stage_ms + residual_ms.
		"total_inference_ms":         s.TotalInferenceMs,
		"tool_ms":                    s.ToolMs,
		"framework_stage_ms":         s.FrameworkStageMs,
		"residual_ms":                s.ResidualMs,
		"fallback_count":             s.FallbackCount,
		"tool_call_count":            s.ToolCallCount,
		"guard_retry_count":          s.GuardRetryCount,
		"replay_suppression_count":   s.ReplaySuppressionCount,
		"request_messages":           s.RequestMessages,
		"request_tools":              s.RequestTools,
		"request_approx_tokens":      s.RequestApproxTokens,
		"request_tool_schema_tokens": s.RequestToolSchemaTokens,
		"request_assembled_tokens":   s.RequestAssembledTokens,
		"request_tool_schemas_json":  s.RequestToolSchemasJSON,
		"context_pressure":           s.ContextPressure,
		"resource_pressure":          s.ResourcePressure,
		"primary_diagnosis":          s.PrimaryDiagnosis,
		"diagnosis_confidence":       s.DiagnosisConfidence,
		"user_narrative":             typedSummary.UserNarrative,
		"operator_narrative":         typedSummary.OperatorNarrative,
		"created_at":                 s.CreatedAt,
	}
	if strings.TrimSpace(s.RecommendationsJSON) != "" {
		var recommendations any
		if json.Unmarshal([]byte(s.RecommendationsJSON), &recommendations) == nil {
			summary["recommendations"] = recommendations
		}
	}
	if strings.TrimSpace(s.ResourceSnapshotJSON) != "" {
		var resourceSnapshot any
		if json.Unmarshal([]byte(s.ResourceSnapshotJSON), &resourceSnapshot) == nil {
			summary["resource_snapshot"] = resourceSnapshot
		}
	}
	return summary
}

// TurnDiagnosticsData assembles the canonical turn-diagnostics artifact (summary + the
// event trail) for a turn. Shared by the HTTP route and the dashboard WS control so both
// surface identical canonical RCA data. Returns sql.ErrNoRows (via the summary scan) when
// the turn has no diagnostics row.
func TurnDiagnosticsData(ctx context.Context, store *db.Store, turnID string) (map[string]any, error) {
	s, err := db.NewRouteQueries(store).ScanTurnDiagnostics(ctx, turnID)
	if err != nil {
		return nil, err
	}
	events, typed, err := loadTurnDiagnosticEvents(ctx, store, turnID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"route_family": "traces",
		"artifact":     "turn_diagnostics",
		"fidelity":     "macro_detail",
		"turn_id":      s.TurnID,
		"summary":      buildTurnDiagnosticsSummary(s, typed),
		"events":       events,
	}, nil
}
