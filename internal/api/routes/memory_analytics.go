package routes

import (
	"net/http"

	"roboticus/internal/db"
	"roboticus/internal/memorystate"
)

// GetMemoryAnalytics returns memory system health metrics.
// Accepts ?hours=24 query parameter for the aggregation window.
func GetMemoryAnalytics(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hours := parseIntParam(r, "hours", 24)
		data, err := memorystate.Analytics(r.Context(), store, hours)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query memory analytics")
			return
		}
		writeJSON(w, http.StatusOK, data)
	}
}
