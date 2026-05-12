package routes

import (
	"net/http"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	buildversion "roboticus/internal/version"
)

// AgentStatus returns agent diagnostics matching the Rust response shape.
func AgentStatus(llmSvc *llm.Service, cfg *core.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		providers := llmSvc.Status()
		primary := cfg.Models.Primary
		if primary == "" {
			primary = "auto"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"state":                  "running",
			"name":                   cfg.Agent.Name,
			"agent_name":             cfg.Agent.Name,
			"agent_id":               cfg.Agent.ID,
			"status":                 "ok",
			"uptime":                 time.Since(processStartTime).String(),
			"uptime_seconds":         time.Since(processStartTime).Seconds(),
			"version":                buildversion.Version,
			"primary_model":          primary,
			"active_model":           primary,
			"primary_provider_state": "closed",
			"cache_entries":          0,
			"cache_hit_rate_pct":     0.0,
			"providers":              providers,
		})
	}
}
