package routes

import (
	"encoding/json"
	"errors"
	"net/http"

	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// routingProfileResponse is the GET response, including both persisted weights
// and the weights the router is actually using right now.
type routingProfileResponse struct {
	llm.RoutingProfile
	ActiveWeights *llm.RoutingProfile `json:"active_weights,omitempty"`
}

// GetRoutingProfile returns the persisted routing profile weights plus,
// when a router is provided, the weights the router is actually using.
func GetRoutingProfile(store *db.Store, router ...*llm.Router) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		persisted, ok := llm.LoadRoutingProfile(r.Context(), store)
		if !ok {
			persisted = llm.DefaultRoutingWeights()
		}
		resp := routingProfileResponse{RoutingProfile: llm.RoutingProfileOf(persisted)}

		// Include active weights from the live router when available.
		if len(router) > 0 && router[0] != nil {
			active := llm.RoutingProfileOf(router[0].GetRoutingWeights())
			resp.ActiveWeights = &active
		}

		writeJSON(w, http.StatusOK, resp)
	}
}

// PutRoutingProfile validates, normalizes, and persists routing profile weights.
// When router is non-nil, the weights are applied to the live router immediately.
func PutRoutingProfile(store *db.Store, router ...*llm.Router) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var profile llm.RoutingProfile
		if err := json.NewDecoder(r.Body).Decode(&profile); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}

		var live *llm.Router
		if len(router) > 0 {
			live = router[0]
		}
		saved, err := llm.SaveRoutingProfile(r.Context(), store, live, profile.Weights())
		switch {
		case errors.Is(err, llm.ErrRoutingWeightNegative), errors.Is(err, llm.ErrRoutingWeightsZero):
			writeError(w, http.StatusBadRequest, err.Error())
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}

		writeJSON(w, http.StatusOK, llm.RoutingProfileOf(saved))
	}
}
