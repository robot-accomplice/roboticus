package routes

import (
	"net/http"

	"roboticus/internal/db"
	"roboticus/internal/statsstate"
)

// GetThrottleStats returns abuse event statistics for the throttle dashboard.
func GetThrottleStats(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hours := parseIntParam(r, "hours", 24)
		payload, err := statsstate.ReadThrottleStats(r.Context(), store, hours)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query throttle totals")
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}
