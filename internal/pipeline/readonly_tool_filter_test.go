package pipeline

import (
	"testing"

	"roboticus/internal/llm"
)

// Under a read-only agency action the selected surface must not even offer
// state-changing tools, so the model isn't tempted into a mutating call it
// would only get blocked on (wasting a bounded agency React turn). Read-only
// tools (task-status, recall_memory) stay; MakesExecutionProgress tools
// (orchestrate-subagents, retry-task) are dropped.
func TestFilterReadOnlyToolDefs(t *testing.T) {
	defs := []llm.ToolDef{
		{Function: llm.ToolFuncDef{Name: "task-status"}},
		{Function: llm.ToolFuncDef{Name: "orchestrate-subagents"}},
		{Function: llm.ToolFuncDef{Name: "retry-task"}},
		{Function: llm.ToolFuncDef{Name: "recall_memory"}},
	}
	got, dropped := filterReadOnlyToolDefs(defs)
	if dropped != 2 {
		t.Fatalf("dropped = %d, want 2 (orchestrate-subagents, retry-task)", dropped)
	}
	kept := map[string]bool{}
	for _, d := range got {
		kept[d.Function.Name] = true
	}
	if !kept["task-status"] || !kept["recall_memory"] {
		t.Fatalf("read-only tools were dropped: kept = %v", kept)
	}
	if kept["orchestrate-subagents"] || kept["retry-task"] {
		t.Fatalf("state-changing tools survived the read-only filter: kept = %v", kept)
	}
}
