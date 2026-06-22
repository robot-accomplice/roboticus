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

// Read-only confinement must fail CLOSED: a tool that is not provably read-only
// (an unclassified MCP write tool, e.g. a Slack send_message or fs create_file)
// must be dropped, not slip through because the central semantics map doesn't
// happen to know it writes. Only tools on the read-only allowlist survive.
func TestFilterReadOnlyToolDefs_DropsUnknownTools(t *testing.T) {
	defs := []llm.ToolDef{
		{Function: llm.ToolFuncDef{Name: "recall_memory"}},                    // known read-only -> kept
		{Function: llm.ToolFuncDef{Name: "task-status"}},                      // known read-only -> kept
		{Function: llm.ToolFuncDef{Name: "mcp__slack__send_message"}},         // unknown write -> dropped
		{Function: llm.ToolFuncDef{Name: "create_file"}},                      // unknown write -> dropped
		{Function: llm.ToolFuncDef{Name: "mcp__github__create_pull_request"}}, // unknown write -> dropped
	}
	got, dropped := filterReadOnlyToolDefs(defs)
	if dropped != 3 {
		t.Fatalf("dropped = %d, want 3 (the three unknown/write tools)", dropped)
	}
	kept := map[string]bool{}
	for _, d := range got {
		kept[d.Function.Name] = true
	}
	if !kept["recall_memory"] || !kept["task-status"] {
		t.Fatalf("known read-only tools were dropped: kept = %v", kept)
	}
	if kept["mcp__slack__send_message"] || kept["create_file"] || kept["mcp__github__create_pull_request"] {
		t.Fatalf("unknown/write tools survived the read-only filter (fail-open): kept = %v", kept)
	}
}
