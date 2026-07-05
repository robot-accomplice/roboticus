package routes

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/breakerview"
	"roboticus/internal/llm"
)

// GetBreakers returns the status of all circuit breakers.
func GetBreakers(svc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, breakerview.ReadRoutingBreakers(svc))
	}
}

// ResetBreakers resets ALL circuit breakers, unblocking all providers.
func ResetBreakers(svc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "LLM service not available")
			return
		}
		// Route through the Service so the durable credit-trip record is cleared too
		// (Breakers().ResetAll() only resets the in-memory breakers, leaving a topped-up
		// provider re-excluded on the next restart).
		count := svc.ResetAllBreakers()
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "reset",
			"count":  count,
		})
	}
}

// ResetBreakerProvider resets a single provider's circuit breaker.
func ResetBreakerProvider(svc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		provider := chi.URLParam(r, "provider")
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "LLM service not available")
			return
		}
		// Route through the Service so the durable credit-trip record is cleared too;
		// Breakers().ResetProvider() alone leaves the provider re-excluded on restart.
		if err := svc.ResetBreaker(provider); err != nil {
			writeError(w, http.StatusNotFound, "provider breaker not found: "+provider)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":   "reset",
			"provider": provider,
		})
	}
}
