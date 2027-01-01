package routes

import (
	"encoding/json"
	"net/http"

	"roboticus/internal/db"
	"roboticus/internal/modelbench"
)

// RescoreExerciseResults recomputes persisted exercise quality/pass values
// using the current scoring regime. It exists so benchmark-rubric changes do
// not force blind reruns when raw prompt/response artifacts are already stored.
func RescoreExerciseResults(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Models []string `json:"models,omitempty"`
			RunID  string   `json:"run_id,omitempty"`
			DryRun bool     `json:"dry_run,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}

		result, err := modelbench.RescoreExerciseResults(r.Context(), store, modelbench.RescoreRequest{
			Models: req.Models,
			RunID:  req.RunID,
			DryRun: req.DryRun,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to update rescored exercise result")
			return
		}

		writeJSON(w, http.StatusOK, result)
	}
}
