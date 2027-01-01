package agent

import (
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

func TestToolFinishedEventDetails_RecordsRecalledMemorySourceTurnIDs(t *testing.T) {
	details := toolFinishedEventDetails(ToolExecutionRecord{
		ToolCallID: "tc-1",
		ToolName:   "recall_memory",
		Status:     "success",
		DurationMs: 12,
		RecalledMemories: []agenttools.RecalledMemoryOrigin{
			{
				MemoryID:        "ep-1",
				SourceTable:     "episodic_memory",
				SourceTurnID:    "turn-origin-1",
				SourceSessionID: "sess-origin-1",
			},
		},
	})
	raw, ok := details["recalled_memories"]
	if !ok {
		t.Fatal("expected recalled_memories in tool_call_finished details")
	}
	origins, ok := raw.([]agenttools.RecalledMemoryOrigin)
	if !ok || len(origins) != 1 || origins[0].SourceTurnID != "turn-origin-1" {
		t.Fatalf("unexpected recalled_memories payload: %#v", raw)
	}
}
