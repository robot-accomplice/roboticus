package routes

import (
	"net/http"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/statsstate"
)

// GetCosts returns per-request cost rows for the dashboard cost table and charts.
func GetCosts(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := parseIntParam(r, "limit", 500)
		costs, err := statsstate.ReadCosts(r.Context(), store, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query cost rows")
			return
		}
		writeJSON(w, http.StatusOK, costs)
	}
}

// GetCacheStats returns semantic cache statistics including hit_rate.
func GetCacheStats(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		stats, err := statsstate.ReadCacheStats(r.Context(), store)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, stats)
	}
}

// GetTransactions returns recent financial transactions.
func GetTransactions(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := parseIntParam(r, "limit", 50)
		txns, err := statsstate.ReadTransactions(r.Context(), store, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query transactions")
			return
		}
		writeJSON(w, http.StatusOK, txns)
	}
}

// GetCapacity returns provider capacity metrics from the LLM service.
// The dashboard expects sustained_hot, near_capacity, and headroom fields
// derived from the circuit breaker state for each provider.
func GetCapacity(llmSvc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, statsstate.ReadCapacity(llmSvc))
	}
}

// GetEfficiency returns efficiency metrics aggregated from inference_costs.
func GetEfficiency(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		efficiency, err := statsstate.ReadEfficiency(r.Context(), store, r.URL.Query().Get("period"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query efficiency metrics")
			return
		}
		writeJSON(w, http.StatusOK, efficiency)
	}
}

// GetModelSelections returns model selection events for the decision graph.
func GetModelSelections(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := parseIntParam(r, "limit", 50)
		payload, err := statsstate.ReadModelSelections(r.Context(), store, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query model selections")
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

// GetRoutingDiagnostics returns routing config for the efficiency page.
func GetRoutingDiagnostics(store *db.Store, cfg *core.Config, llmSvc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		specs := make([]string, 0, 1+len(cfg.Models.Fallback))
		if strings.TrimSpace(cfg.Models.Primary) != "" {
			specs = append(specs, cfg.Models.Primary)
		}
		specs = append(specs, cfg.Models.Fallback...)
		policies := effectiveModelPolicies(r.Context(), store, cfg)
		overrides := make(map[string]llm.RoleEligibility, len(cfg.Models.RoleEligibility))
		for model, eligibility := range cfg.Models.RoleEligibility {
			overrides[model] = llm.RoleEligibility{
				Orchestrator: eligibility.Orchestrator,
				Subagent:     eligibility.Subagent,
				Reason:       eligibility.Reason,
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"config": map[string]any{
				"routing_mode":      cfg.Models.Routing.Mode,
				"primary":           cfg.Models.Primary,
				"fallbacks":         cfg.Models.Fallback,
				"policy":            cfg.Models.Policy,
				"persisted_policy":  db.ListModelPolicies(r.Context(), store),
				"cost_aware":        cfg.Models.Routing.CostAware,
				"cost_weight":       cfg.Models.Routing.CostWeight,
				"role_eligibility":  cfg.Models.RoleEligibility,
				"effective_policy":  llm.EffectiveModelPolicy(specs, policies),
				"effective_targets": llm.EffectiveRoleEligibility(specs, overrides),
			},
		})
	}
}

// GetRecommendations returns optimization recommendations.
func GetRecommendations(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		payload, err := statsstate.ReadRecommendations(r.Context(), store, r.URL.Query().Get("period"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to analyze recommendations")
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

// GetTimeseries returns time series data for overview sparklines.
func GetTimeseries(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		days := parseIntParam(r, "days", 7)
		payload, err := statsstate.ReadTimeseries(r.Context(), store, days)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query timeseries")
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

// GetEscalationStats returns tiered inference escalation stats.
func GetEscalationStats(llmSvc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if llmSvc != nil && llmSvc.Escalation != nil {
			stats := llmSvc.Escalation.Stats()
			stats["local_acceptance_rate_pct"] = int64(llmSvc.Escalation.LocalAcceptanceRate() * 100)
			stats["cache_hit_rate_pct"] = int64(llmSvc.Escalation.CacheHitRate() * 100)
			writeJSON(w, http.StatusOK, stats)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{})
	}
}
