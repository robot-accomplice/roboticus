package routes

import (
	"context"
	"net/http"

	"roboticus/internal/agency"
	"roboticus/internal/agencystate"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

type AgencyEvaluator interface {
	Evaluate(ctx context.Context) ([]agency.EvaluationResult, error)
}

func GetAgencyState(store *db.Store, cfg *core.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		snap, err := agencystate.BuildSnapshot(r.Context(), store, cfg)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "read agency state: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, snap)
	}
}

func PostAgencyEvaluate(evaluator AgencyEvaluator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if evaluator == nil {
			writeError(w, http.StatusServiceUnavailable, "agency service unavailable")
			return
		}
		results, err := evaluator.Evaluate(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "evaluate agency candidates: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"results": results,
		})
	}
}
