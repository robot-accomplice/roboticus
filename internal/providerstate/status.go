package providerstate

import (
	"roboticus/internal/llm"
)

// ReadAvailableModels returns the configured model/provider status projection
// shared by REST and websocket surfaces.
func ReadAvailableModels(llmSvc *llm.Service) map[string]any {
	providers := []llm.ProviderStatus{}
	if llmSvc != nil {
		providers = llmSvc.Status()
	}
	return map[string]any{"models": providers}
}
