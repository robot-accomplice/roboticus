package routes

import "roboticus/internal/tracestate"

func pipelineHealthFromStages(stagesJSON string) map[string]any {
	return tracestate.HealthFromStages(stagesJSON)
}
