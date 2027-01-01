package agent

import (
	"context"
	"testing"

	"roboticus/internal/llm"
)

// On 2026-12-05 (turn f5d2fe9a) ghola was already on the turn's tool list, in 4th place. The tool
// budget keeps the tail and evicted it. The model called request_tools(["ghola", ...]); the hook saw
// ghola was present and left it where it was, while it answered "Hydrated onto your tool surface:
// ghola". The next request evicted ghola again, Strata did not parse a call to a tool it was not
// offered, and the reply was the raw <tool_call> text. A tool the model asks for must take the place
// the budget protects, whether or not it was already listed.
func TestBuildRequestToolsHook_RequestedToolSurvivesTheBudget(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&testTool{}) // Name() == "echo"
	session := NewSession("sess-rehydrate", "agent-1", "TestBot")
	floorDef := toolDef("request_tools", 40)
	echoDef := reg.DefFor("echo")
	session.SetSelectedToolDefs([]llm.ToolDef{floorDef, echoDef, toolDef("browser_tabs", 400), toolDef("browser_click", 400)})

	buildRequestToolsHook(context.Background(), session, reg, nil)([]string{"echo"})

	floor := map[string]struct{}{"request_tools": {}}
	// Room for the floor and one more tool.
	budget := estimateForTest(floorDef) + estimateForTest(toolDef("browser_tabs", 400))
	kept, _ := boundToolDefsToBudget(session.SelectedToolDefs(), floor, budget, estimateForTest)
	if !names(kept)["echo"] {
		t.Fatalf("the tool the model just asked for was evicted; kept=%v", names(kept))
	}
}
