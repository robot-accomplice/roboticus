package mcp

import (
	"encoding/json"
	"testing"
)

// parallel_tool_calls is an operator opt-in per server: absent means sequential, because Roboticus
// cannot know whether a third-party server tolerates concurrent calls.
func TestMcpServerConfig_ParallelToolCallsDefaultsOff(t *testing.T) {
	var off, on McpServerConfig
	if err := json.Unmarshal([]byte(`{"name":"a"}`), &off); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"name":"b","parallel_tool_calls":true}`), &on); err != nil {
		t.Fatal(err)
	}
	if off.ParallelToolCalls {
		t.Error("absent setting must be false")
	}
	if !on.ParallelToolCalls {
		t.Error("parallel_tool_calls=true must decode")
	}
}
