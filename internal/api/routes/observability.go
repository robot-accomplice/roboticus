package routes

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/db"
	"roboticus/internal/tracestate"
)

// ListObservabilityTraces returns pipeline traces with pagination.
func ListObservabilityTraces(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := parseIntParam(r, "limit", 50)
		offset := parseIntParam(r, "offset", 0)
		payload, err := tracestate.ListObservabilityTraces(r.Context(), store, limit, offset)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query observability traces")
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

// TraceWaterfall returns trace stages as a waterfall JSON structure.
// The dashboard passes turn_id as the {id} URL param, so we look up
// by both id and turn_id to handle either case.
func TraceWaterfall(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		row := db.NewRouteQueries(store).GetTraceByIDOrTurnID(r.Context(), id)
		var traceID, turnID, channel, stagesJSON, createdAt string
		var totalMs int64
		err := row.Scan(&traceID, &turnID, &channel, &totalMs, &stagesJSON, &createdAt)
		if err != nil {
			writeError(w, http.StatusNotFound, "trace not found")
			return
		}

		var stages any
		if json.Unmarshal([]byte(stagesJSON), &stages) != nil {
			stages = []any{}
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"route_family": "observability_traces",
			"artifact":     "trace_waterfall",
			"fidelity":     "waterfall",
			"id":           traceID,
			"turn_id":      turnID,
			"channel":      channel,
			"total_ms":     totalMs,
			"stages":       stages,
			"created_at":   createdAt,
			"format":       "waterfall",
		})
	}
}

// DelegationOutcomes returns delegation outcome records.
func DelegationOutcomes(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := parseIntParam(r, "limit", 50)
		payload, err := tracestate.ListDelegationOutcomes(r.Context(), store, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query delegation outcomes")
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

// DelegationStats returns aggregate delegation statistics.
func DelegationStats(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		payload, err := tracestate.DelegationStats(r.Context(), store)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

// TurnStats returns content-free rolling latency attribution aggregates over
// reconciled turn_diagnostics rows (KOP-210).
func TurnStats(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		window := r.URL.Query().Get("window")
		payload, err := tracestate.TurnDiagnosticsStats(r.Context(), store, window)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to aggregate turn diagnostics")
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}
