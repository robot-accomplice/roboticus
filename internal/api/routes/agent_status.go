package routes

import (
	"net/http"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/statusstate"
)

// AgentStatus returns agent diagnostics matching the Rust response shape.
func AgentStatus(llmSvc *llm.Service, cfg *core.Config, tier llm.EmbeddingTier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, statusstate.ReadAgentStatus(llmSvc, cfg, processStartTime, tier))
	}
}
