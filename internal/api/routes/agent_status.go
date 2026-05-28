package routes

import (
	"net/http"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/statusstate"
)

// AgentStatus returns agent diagnostics matching the Rust response shape. The
// embedding tier is read per-request via tierFn so a runtime reprovision is
// reflected immediately rather than frozen at route registration.
func AgentStatus(llmSvc *llm.Service, cfg *core.Config, tierFn func() llm.EmbeddingTier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tier := llm.EmbeddingTier{}
		if tierFn != nil {
			tier = tierFn()
		}
		writeJSON(w, http.StatusOK, statusstate.ReadAgentStatus(llmSvc, cfg, processStartTime, tier))
	}
}
