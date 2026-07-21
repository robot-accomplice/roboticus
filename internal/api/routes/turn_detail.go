package routes

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/sessionstate"
	"roboticus/internal/turnanalysis"
	"roboticus/internal/turnstate"
)

// GetTurnContext returns context window analysis for a turn from context_snapshots.
func GetTurnContext(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		turnID := chi.URLParam(r, "id")
		result, err := turnstate.Context(r.Context(), store, turnID)
		if err != nil {
			if errors.Is(err, turnstate.ErrNotFound) {
				writeError(w, http.StatusNotFound, "turn context not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to query turn context")
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// PutTurnFeedback updates an existing turn feedback row.
func PutTurnFeedback(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		var req struct {
			Grade   int    `json:"grade"`
			Comment string `json:"comment"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		err := sessionstate.UpdateTurnFeedback(r.Context(), store, sessionstate.TurnFeedbackInput{
			TurnID:  id,
			Grade:   req.Grade,
			Comment: req.Comment,
		})
		if errors.Is(err, sessionstate.ErrInvalidFeedback) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, sessionstate.ErrNotFound) {
			writeError(w, http.StatusNotFound, "feedback not found for this turn")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "updated", "turn_id": id})
	}
}

// GetTurnTools returns tool calls for a turn from the tool_calls table.
func GetTurnTools(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		turnID := chi.URLParam(r, "id")
		result, err := turnstate.Tools(r.Context(), store, turnID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query turn tools")
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// GetTurnTips returns optimization tips for a turn based on inference data.
func GetTurnTips(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		turnID := chi.URLParam(r, "id")
		result, err := turnstate.Tips(r.Context(), store, turnID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query turn tips")
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// GetTurnModelSelection returns model selection details for a turn.
func GetTurnModelSelection(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		turnID := chi.URLParam(r, "id")
		result, err := turnstate.ModelSelection(r.Context(), store, turnID)
		if err != nil {
			if errors.Is(err, turnstate.ErrNotFound) {
				writeError(w, http.StatusNotFound, "turn model selection not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to query turn model selection")
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// AnalyzeTurn returns turn analysis based on available data.
// When an LLM service is available, heuristic tips are sent to the LLM
// for a deeper remediation analysis matching the Rust behavior.
func AnalyzeTurn(store *db.Store, llmSvc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		turnID := chi.URLParam(r, "id")
		result, err := turnanalysis.Analyze(r.Context(), store, llmSvc, turnID)
		if errors.Is(err, turnstate.ErrNotFound) {
			writeError(w, http.StatusNotFound, "turn not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to analyze turn")
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}
