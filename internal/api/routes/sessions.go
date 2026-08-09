package routes

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/sessionstate"
)

// ListSessions returns all sessions, optionally filtered to only those with flight records.
func ListSessions(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		payload, err := BuildSessionsPayload(r.Context(), store, SessionListOptions{
			HasFlightRecords: r.URL.Query().Get("has_flight_records") == "true",
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

// CreateSession creates a new session.
// The scope_key is made unique per session to avoid UNIQUE constraint violations
// on the (agent_id, scope_key) partial index for active sessions.
func CreateSession(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			AgentID string `json:"agent_id"`
			Scope   string `json:"scope"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if req.AgentID == "" {
			req.AgentID = "default"
		}
		if req.Scope == "" {
			req.Scope = "api"
		}

		session, err := CreateSessionRecord(r.Context(), store, req.AgentID, req.Scope)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, session)
	}
}

// GetSession returns a single session.
func GetSession(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		detail, err := BuildSessionDetailPayload(r.Context(), store, id)
		if err != nil {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		writeJSON(w, http.StatusOK, detail["session"])
	}
}

// ListMessages returns messages for a session.
func ListMessages(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sessionID := chi.URLParam(r, "id")
		detail, err := BuildSessionDetailPayload(r.Context(), store, sessionID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"messages": detail["messages"]})
	}
}

// PostMessage sends a message to a session via the pipeline.
func PostMessage(p pipeline.Runner, agentName ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sessionID := chi.URLParam(r, "id")
		var req struct {
			Content string `json:"content"`
			AgentID string `json:"agent_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if req.Content == "" {
			writeError(w, http.StatusBadRequest, "content is required")
			return
		}
		if req.AgentID == "" {
			req.AgentID = "default"
		}

		name := "Roboticus"
		if len(agentName) > 0 && agentName[0] != "" {
			name = agentName[0]
		}
		input := pipeline.Input{
			Content:   req.Content,
			SessionID: sessionID,
			AgentID:   req.AgentID,
			AgentName: name,
			Platform:  "api",
		}

		outcome, err := pipeline.RunPipeline(r.Context(), p, APIPresetFor(r.Context()), input)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, outcome)
	}
}

// ArchiveSession sets a session's status to "archived".
func ArchiveSession(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		result, err := ArchiveSessionRecord(r.Context(), store, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// BackfillNicknames generates nicknames for sessions that lack them.
// It uses the first user message (truncated to 50 chars) as the nickname.
func BackfillNicknames(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		result, err := sessionstate.BackfillNicknames(r.Context(), store)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// AnalyzeSession returns basic analytics for a session.
func AnalyzeSession(store *db.Store, llmSvc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		ctx := r.Context()

		// Verify session exists.
		var createdAt string
		row := db.NewRouteQueries(store).SessionExists(ctx, id)
		if err := row.Scan(&createdAt); err != nil {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}

		turns, err := loadSessionTurnsForAnalysis(ctx, store, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query turns")
			return
		}
		grades := loadSessionGrades(ctx, store, id)

		dedupedTips, _, _ := analyzeSessionTips(id, turns, grades)
		analysis := buildSessionAnalysisText(ctx, llmSvc, id, turns, dedupedTips, grades)

		writeJSON(w, http.StatusOK, map[string]any{
			"session_id":         id,
			"status":             "complete",
			"heuristic_insights": dedupedTips,
			"analysis":           analysis.Text,
			"analysis_model":     analysis.Model,
			"tokens_in":          analysis.TokensIn,
			"tokens_out":         analysis.TokensOut,
			"cost":               analysis.Cost,
		})
	}
}
