package agent

import (
	"context"
	"testing"

	"roboticus/internal/llm"
)

// Rule 14 (future-me ABORT finding): a request_tools hydration must leave a recorded
// trail — requested / loaded / unknown — so a later capability-denial is traceable to
// a hydration attempt from recorded state instead of being a guess. The
// discover->hydrate chain was previously invisible to turn_diagnostics.
func TestBuildRequestToolsHook_RecordsHydration(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&testTool{}) // Name() == "echo"
	session := NewSession("sess-hydrate", "agent-1", "TestBot")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	loaded, unknown := buildRequestToolsHook(ctx, session, reg, nil)([]string{"echo", "no_such_tool_xyz"})

	if len(loaded) != 1 || loaded[0] != "echo" {
		t.Fatalf("a registered tool must load; got loaded=%v", loaded)
	}
	if len(unknown) != 1 || unknown[0] != "no_such_tool_xyz" {
		t.Fatalf("an unregistered name must be unknown; got unknown=%v", unknown)
	}

	var ev *observerEvent
	for i := range obs.events {
		if obs.events[i].eventType == "tools_hydrated" {
			ev = &obs.events[i]
		}
	}
	if ev == nil {
		t.Fatal("a hydration must record a tools_hydrated event so the chain is provable from recorded state")
	}
	if got, _ := ev.details["loaded"].([]string); len(got) != 1 || got[0] != "echo" {
		t.Fatalf("the event must record the loaded names; got details=%v", ev.details)
	}
	if got, _ := ev.details["unknown"].([]string); len(got) != 1 || got[0] != "no_such_tool_xyz" {
		t.Fatalf("the event must record the unknown names; got details=%v", ev.details)
	}
}
