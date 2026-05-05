package routes

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/db"
	"roboticus/internal/pipeline"
	"roboticus/internal/tracestate"
)

// ListTraces returns recent pipeline traces.
func ListTraces(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := parseIntParam(r, "limit", 50)
		resp, err := tracestate.ListTraces(r.Context(), store, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query traces")
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// SearchTraces searches traces by optional tool, guard, duration, and timestamp filters.
func SearchTraces(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := parseIntParam(r, "limit", 50)
		if limit > 200 {
			limit = 200
		}
		toolName := strings.TrimSpace(r.URL.Query().Get("tool_name"))
		guardName := strings.TrimSpace(r.URL.Query().Get("guard_name"))
		minDuration := parseIntParam(r, "min_duration_ms", 0)
		since := strings.TrimSpace(r.URL.Query().Get("since"))
		resp, err := tracestate.SearchTraces(r.Context(), store, tracestate.SearchFilter{
			Limit:         limit,
			ToolName:      toolName,
			GuardName:     guardName,
			MinDurationMS: minDuration,
			Since:         since,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query traces")
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// GetTrace returns a pipeline trace by turn ID with parsed stages.
func GetTrace(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		turnID := chi.URLParam(r, "turn_id")
		resp, err := tracestate.GetTrace(r.Context(), store, turnID)
		if errors.Is(err, tracestate.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "trace not found"})
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query trace")
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// GetReactTrace returns the ReAct trace for a given turn.
func GetReactTrace(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		turnID := chi.URLParam(r, "turn_id")
		resp, err := tracestate.GetReactTrace(r.Context(), store, turnID)
		if errors.Is(err, tracestate.ErrNotFound) {
			writeError(w, http.StatusNotFound, "react trace not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query react trace")
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// ExportTrace returns the full trace as downloadable JSON.
func ExportTrace(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		turnID := chi.URLParam(r, "turn_id")
		resp, err := tracestate.GetTrace(r.Context(), store, turnID)
		if errors.Is(err, tracestate.ErrNotFound) {
			writeError(w, http.StatusNotFound, "trace not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query trace")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", "attachment; filename=trace-"+turnID+".json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// ReplayTrace returns a replay preview for a given trace turn.
func ReplayTrace(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		turnID := chi.URLParam(r, "turn_id")
		resp, err := tracestate.ReplayTrace(r.Context(), store, turnID)
		if errors.Is(err, tracestate.ErrNotFound) {
			writeError(w, http.StatusNotFound, "trace not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query trace")
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// GetTraceFlow returns trace stages with timing diagram data.
func GetTraceFlow(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		turnID := chi.URLParam(r, "turn_id")
		resp, err := tracestate.TraceFlow(r.Context(), store, turnID)
		if errors.Is(err, tracestate.ErrNotFound) {
			writeError(w, http.StatusNotFound, "trace not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query trace")
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// GetTurnDiagnostics returns the canonical RCA artifact for a turn.
func GetTurnDiagnostics(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		turnID := chi.URLParam(r, "turn_id")
		row := db.NewRouteQueries(store).GetTurnDiagnostics(r.Context(), turnID)
		var (
			id, tid, sessionID, channel, status, finalModel, finalProvider            string
			totalMs, inferenceAttempts, fallbackCount, toolCallCount                  int64
			guardRetryCount, verifierRetryCount, replaySuppressionCount               int64
			requestMessages, requestTools, requestApproxTokens                        int64
			contextPressure, resourcePressure, resourceSnapshotJSON, primaryDiagnosis string
			userNarrative, operatorNarrative, recommendationsJSON                     string
			createdAt                                                                 string
			diagnosisConfidence                                                       float64
		)
		if err := row.Scan(
			&id, &tid, &sessionID, &channel, &status, &finalModel, &finalProvider,
			&totalMs, &inferenceAttempts, &fallbackCount, &toolCallCount,
			&guardRetryCount, &verifierRetryCount, &replaySuppressionCount, &requestMessages, &requestTools,
			&requestApproxTokens, &contextPressure, &resourcePressure, &resourceSnapshotJSON, &primaryDiagnosis,
			&diagnosisConfidence, &userNarrative, &operatorNarrative, &recommendationsJSON, &createdAt,
		); err != nil {
			writeError(w, http.StatusNotFound, "turn diagnostics not found")
			return
		}

		eventsRows, err := db.NewRouteQueries(store).ListTurnDiagnosticEvents(r.Context(), turnID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query turn diagnostic events")
			return
		}
		defer func() { _ = eventsRows.Close() }()

		events := make([]map[string]any, 0)
		typedEvents := make([]pipeline.TurnDiagnosticEvent, 0)
		for eventsRows.Next() {
			var (
				eventID, eventTurnID, eventType, parentEventID, eventStatus string
				operatorSummary, userSummary, detailsJSON, eventCreatedAt   string
				seq, atMs, durationMs                                       int64
			)
			if err := eventsRows.Scan(
				&eventID, &eventTurnID, &seq, &eventType, &atMs, &durationMs,
				&parentEventID, &eventStatus, &operatorSummary, &userSummary,
				&detailsJSON, &eventCreatedAt,
			); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to read turn diagnostic event row")
				return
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
			typedEvents = append(typedEvents, pipeline.TurnDiagnosticEvent{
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

		typedSummary := pipeline.TurnDiagnosticSummary{
			TurnID:                 tid,
			SessionID:              sessionID,
			Channel:                channel,
			Status:                 status,
			FinalModel:             finalModel,
			FinalProvider:          finalProvider,
			TotalMs:                totalMs,
			InferenceAttempts:      int(inferenceAttempts),
			FallbackCount:          int(fallbackCount),
			ToolCallCount:          int(toolCallCount),
			GuardRetryCount:        int(guardRetryCount),
			VerifierRetryCount:     int(verifierRetryCount),
			ReplaySuppressionCount: int(replaySuppressionCount),
			RequestMessages:        int(requestMessages),
			RequestTools:           int(requestTools),
			RequestApproxTokens:    int(requestApproxTokens),
			ContextPressure:        contextPressure,
			ResourcePressure:       resourcePressure,
			ResourceSnapshotJSON:   resourceSnapshotJSON,
			PrimaryDiagnosis:       primaryDiagnosis,
			DiagnosisConfidence:    diagnosisConfidence,
			UserNarrative:          userNarrative,
			OperatorNarrative:      operatorNarrative,
			RecommendationsJSON:    recommendationsJSON,
		}
		typedSummary = pipeline.DeriveInterpretiveDiagnosticsSummary(typedSummary, typedEvents)

		summary := map[string]any{
			"id":                       id,
			"turn_id":                  tid,
			"session_id":               sessionID,
			"channel":                  channel,
			"status":                   status,
			"final_model":              finalModel,
			"final_provider":           finalProvider,
			"total_ms":                 totalMs,
			"inference_attempts":       inferenceAttempts,
			"fallback_count":           fallbackCount,
			"tool_call_count":          toolCallCount,
			"guard_retry_count":        guardRetryCount,
			"verifier_retry_count":     verifierRetryCount,
			"replay_suppression_count": replaySuppressionCount,
			"request_messages":         requestMessages,
			"request_tools":            requestTools,
			"request_approx_tokens":    requestApproxTokens,
			"context_pressure":         contextPressure,
			"resource_pressure":        resourcePressure,
			"primary_diagnosis":        primaryDiagnosis,
			"diagnosis_confidence":     diagnosisConfidence,
			"user_narrative":           typedSummary.UserNarrative,
			"operator_narrative":       typedSummary.OperatorNarrative,
			"created_at":               createdAt,
		}
		if strings.TrimSpace(recommendationsJSON) != "" {
			var recommendations any
			if json.Unmarshal([]byte(recommendationsJSON), &recommendations) == nil {
				summary["recommendations"] = recommendations
			}
		}
		if strings.TrimSpace(resourceSnapshotJSON) != "" {
			var resourceSnapshot any
			if json.Unmarshal([]byte(resourceSnapshotJSON), &resourceSnapshot) == nil {
				summary["resource_snapshot"] = resourceSnapshot
			}
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"route_family": "traces",
			"artifact":     "turn_diagnostics",
			"fidelity":     "macro_detail",
			"turn_id":      tid,
			"summary":      summary,
			"events":       events,
		})
	}
}
