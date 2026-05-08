package routes

import (
	"net/http"

	"roboticus/internal/agencystate"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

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
