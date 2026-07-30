package routes

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/db"
	"roboticus/internal/pipeline"
)

// turnDiagnosticsRow holds the raw scanned summary fields for a turn's RCA
// artifact, shared between the typed and map projections.
type turnDiagnosticsRow struct {
	id, tid, sessionID, channel, status, finalModel, finalProvider            string
	totalMs, inferenceAttempts, fallbackCount, toolCallCount                  int64
	guardRetryCount, verifierRetryCount, replaySuppressionCount               int64
	requestMessages, requestTools, requestApproxTokens                        int64
	requestToolSchemaTokens, requestAssembledTokens                           int64
	requestToolSchemasJSON                                                    string
	contextPressure, resourcePressure, resourceSnapshotJSON, primaryDiagnosis string
	userNarrative, operatorNarrative, recommendationsJSON                     string
	createdAt                                                                 string
	diagnosisConfidence                                                       float64
}

// scanTurnDiagnosticsSummary loads the canonical turn-diagnostics summary row.
func scanTurnDiagnosticsSummary(ctx context.Context, store *db.Store, turnID string) (turnDiagnosticsRow, error) {
	row := db.NewRouteQueries(store).GetTurnDiagnostics(ctx, turnID)
	var s turnDiagnosticsRow
	err := row.Scan(
		&s.id, &s.tid, &s.sessionID, &s.channel, &s.status, &s.finalModel, &s.finalProvider,
		&s.totalMs, &s.inferenceAttempts, &s.fallbackCount, &s.toolCallCount,
		&s.guardRetryCount, &s.verifierRetryCount, &s.replaySuppressionCount, &s.requestMessages, &s.requestTools,
		&s.requestApproxTokens, &s.requestToolSchemaTokens, &s.requestAssembledTokens,
		&s.requestToolSchemasJSON, &s.contextPressure, &s.resourcePressure, &s.resourceSnapshotJSON, &s.primaryDiagnosis,
		&s.diagnosisConfidence, &s.userNarrative, &s.operatorNarrative, &s.recommendationsJSON, &s.createdAt,
	)
	return s, err
}

// loadTurnDiagnosticEvents reads the diagnostic event trail for a turn,
// returning both the wire (map) projection and the typed events used to derive
// the interpretive summary. On a row-level read error it writes the error to w
// and returns ok=false.
func loadTurnDiagnosticEvents(ctx context.Context, store *db.Store, turnID string) (events []map[string]any, typed []pipeline.TurnDiagnosticEvent, err error) {
	eventsRows, qerr := db.NewRouteQueries(store).ListTurnDiagnosticEvents(ctx, turnID)
	if qerr != nil {
		return nil, nil, fmt.Errorf("query turn diagnostic events: %w", qerr)
	}
	defer func() { _ = eventsRows.Close() }()

	events = make([]map[string]any, 0)
	typed = make([]pipeline.TurnDiagnosticEvent, 0)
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
		typed = append(typed, pipeline.TurnDiagnosticEvent{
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
func buildTurnDiagnosticsSummary(s turnDiagnosticsRow, typedEvents []pipeline.TurnDiagnosticEvent) map[string]any {
	typedSummary := pipeline.TurnDiagnosticSummary{
		TurnID:                  s.tid,
		SessionID:               s.sessionID,
		Channel:                 s.channel,
		Status:                  s.status,
		FinalModel:              s.finalModel,
		FinalProvider:           s.finalProvider,
		TotalMs:                 s.totalMs,
		InferenceAttempts:       int(s.inferenceAttempts),
		FallbackCount:           int(s.fallbackCount),
		ToolCallCount:           int(s.toolCallCount),
		GuardRetryCount:         int(s.guardRetryCount),
		VerifierRetryCount:      int(s.verifierRetryCount),
		ReplaySuppressionCount:  int(s.replaySuppressionCount),
		RequestMessages:         int(s.requestMessages),
		RequestTools:            int(s.requestTools),
		RequestApproxTokens:     int(s.requestApproxTokens),
		RequestToolSchemaTokens: int(s.requestToolSchemaTokens),
		RequestAssembledTokens:  int(s.requestAssembledTokens),
		RequestToolSchemasJSON:  s.requestToolSchemasJSON,
		ContextPressure:         s.contextPressure,
		ResourcePressure:        s.resourcePressure,
		ResourceSnapshotJSON:    s.resourceSnapshotJSON,
		PrimaryDiagnosis:        s.primaryDiagnosis,
		DiagnosisConfidence:     s.diagnosisConfidence,
		UserNarrative:           s.userNarrative,
		OperatorNarrative:       s.operatorNarrative,
		RecommendationsJSON:     s.recommendationsJSON,
	}
	typedSummary = pipeline.DeriveInterpretiveDiagnosticsSummary(typedSummary, typedEvents)

	summary := map[string]any{
		"id":                         s.id,
		"turn_id":                    s.tid,
		"session_id":                 s.sessionID,
		"channel":                    s.channel,
		"status":                     s.status,
		"final_model":                s.finalModel,
		"final_provider":             s.finalProvider,
		"total_ms":                   s.totalMs,
		"inference_attempts":         s.inferenceAttempts,
		"fallback_count":             s.fallbackCount,
		"tool_call_count":            s.toolCallCount,
		"guard_retry_count":          s.guardRetryCount,
		"verifier_retry_count":       s.verifierRetryCount,
		"replay_suppression_count":   s.replaySuppressionCount,
		"request_messages":           s.requestMessages,
		"request_tools":              s.requestTools,
		"request_approx_tokens":      s.requestApproxTokens,
		"request_tool_schema_tokens": s.requestToolSchemaTokens,
		"request_assembled_tokens":   s.requestAssembledTokens,
		"request_tool_schemas_json":  s.requestToolSchemasJSON,
		"context_pressure":           s.contextPressure,
		"resource_pressure":          s.resourcePressure,
		"primary_diagnosis":          s.primaryDiagnosis,
		"diagnosis_confidence":       s.diagnosisConfidence,
		"user_narrative":             typedSummary.UserNarrative,
		"operator_narrative":         typedSummary.OperatorNarrative,
		"created_at":                 s.createdAt,
	}
	if strings.TrimSpace(s.recommendationsJSON) != "" {
		var recommendations any
		if json.Unmarshal([]byte(s.recommendationsJSON), &recommendations) == nil {
			summary["recommendations"] = recommendations
		}
	}
	if strings.TrimSpace(s.resourceSnapshotJSON) != "" {
		var resourceSnapshot any
		if json.Unmarshal([]byte(s.resourceSnapshotJSON), &resourceSnapshot) == nil {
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
	s, err := scanTurnDiagnosticsSummary(ctx, store, turnID)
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
		"turn_id":      s.tid,
		"summary":      buildTurnDiagnosticsSummary(s, typed),
		"events":       events,
	}, nil
}
