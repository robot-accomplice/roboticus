package pipeline

import (
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// filterReadOnlyToolDefs drops tools that make execution progress (writes,
// scheduling, execution, delegation), keeping only read-only tools. Applied to
// the selected surface when the turn runs under a read-only agency action class
// so the model is never offered a state-changing tool. Returns the filtered
// defs and the number dropped.
func filterReadOnlyToolDefs(defs []llm.ToolDef) ([]llm.ToolDef, int) {
	kept := defs[:0:0]
	dropped := 0
	for _, d := range defs {
		if agenttools.MakesExecutionProgress(d.Function.Name) {
			dropped++
			continue
		}
		kept = append(kept, d)
	}
	return kept, dropped
}
