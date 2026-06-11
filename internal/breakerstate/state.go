package breakerstate

import "roboticus/internal/llm"

func ReadStatus(llmSvc *llm.Service) map[string]any {
	providers := []llm.ProviderStatus{}
	if llmSvc != nil {
		providers = llmSvc.Status()
	}

	note := "closed"
	for _, p := range providers {
		if p.State == llm.CircuitOpen {
			note = "open"
			break
		}
		if p.State == llm.CircuitHalfOpen {
			note = "half-open"
		}
	}

	return map[string]any{
		"breakers": providers,
		"note":     note,
	}
}

func ReadRoutingBreakers(llmSvc *llm.Service) map[string]any {
	if llmSvc == nil {
		return map[string]any{"breakers": map[string]any{}}
	}
	breakers := llmSvc.Breakers()
	if breakers == nil {
		return map[string]any{"breakers": map[string]any{}}
	}
	return map[string]any{"breakers": breakers.Status()}
}
