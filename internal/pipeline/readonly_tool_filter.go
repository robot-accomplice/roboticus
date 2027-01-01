package pipeline

import (
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// filterReadOnlyToolDefs keeps only tools that are provably read-only, dropping
// everything else. Applied to the selected surface when the turn runs under a
// read-only agency action class so the model is never offered a state-changing
// tool. This fails CLOSED: a tool that is not on the read-only allowlist
// (a write, scheduling, execution, delegation tool OR an unclassified
// OperationUnknown tool such as an MCP send/create) is dropped, so an unknown
// MCP write cannot slip through as "read-only". Returns the filtered defs and
// the number dropped.
func filterReadOnlyToolDefs(defs []llm.ToolDef) ([]llm.ToolDef, int) {
	kept := defs[:0:0]
	dropped := 0
	for _, d := range defs {
		if !agenttools.IsReadOnlyExploration(d.Function.Name) {
			dropped++
			continue
		}
		kept = append(kept, d)
	}
	return kept, dropped
}
