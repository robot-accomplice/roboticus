package statsstate

import "roboticus/internal/llm"

// ReadCapacity projects provider breaker health into the dashboard capacity shape.
func ReadCapacity(llmSvc *llm.Service) map[string]any {
	providers := make(map[string]any)
	if llmSvc == nil {
		return map[string]any{"providers": providers}
	}

	for _, p := range llmSvc.Status() {
		sustainedHot := p.State == llm.CircuitOpen
		nearCapacity := p.State == llm.CircuitHalfOpen
		headroom := 1.0
		if sustainedHot {
			headroom = 0.0
		} else if nearCapacity {
			headroom = 0.25
		}

		stateLabel := "closed"
		switch p.State {
		case llm.CircuitOpen:
			stateLabel = "open"
		case llm.CircuitHalfOpen:
			stateLabel = "half-open"
		}

		providers[p.Name] = map[string]any{
			"state":         stateLabel,
			"health_state":  p.HealthState,
			"reason":        p.Reason,
			"format":        p.Format,
			"is_local":      p.IsLocal,
			"sustained_hot": sustainedHot,
			"near_capacity": nearCapacity,
			"headroom":      headroom,
		}
	}

	return map[string]any{"providers": providers}
}
