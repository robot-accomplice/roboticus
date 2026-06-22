package routes

import (
	"net/http"

	"roboticus/internal/db"
	"roboticus/internal/statsview"
)

// GenerateRecommendations returns a visible deep-analysis payload built from
// current prompt-performance metrics. It is not a silent alias for the normal
// recommendations endpoint.
func GenerateRecommendations(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		payload, err := statsview.GenerateRecommendationAnalysis(r.Context(), store, r.URL.Query().Get("period"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to build recommendation analysis")
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}
