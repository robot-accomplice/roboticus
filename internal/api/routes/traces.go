package routes

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/db"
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
		s, err := scanTurnDiagnosticsSummary(r.Context(), store, turnID)
		if err != nil {
			writeError(w, http.StatusNotFound, "turn diagnostics not found")
			return
		}

		events, typedEvents, ok := loadTurnDiagnosticEvents(w, r.Context(), store, turnID)
		if !ok {
			return
		}

		summary := buildTurnDiagnosticsSummary(s, typedEvents)

		writeJSON(w, http.StatusOK, map[string]any{
			"route_family": "traces",
			"artifact":     "turn_diagnostics",
			"fidelity":     "macro_detail",
			"turn_id":      s.tid,
			"summary":      summary,
			"events":       events,
		})
	}
}
