package tools

import (
	"context"
	"strings"
	"testing"
)

// The posture must reach the MODEL, not just exist in config. get_runtime_context is the surface the
// agent consults, so a posture the runtime knows but never states is no better than not knowing it.
func TestRuntimeContext_ReportsBrowserActuation(t *testing.T) {
	tool := &RuntimeContextTool{}

	shadow := &Context{Workspace: "/w", BrowserActuation: "shadow (plan-only: clicks STAGED)"}
	res, err := tool.Execute(context.Background(), "{}", shadow)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(res.Output, "Browser Actuation:") {
		t.Fatal("runtime context omits the browser actuation line entirely")
	}
	if !strings.Contains(res.Output, "STAGED") {
		t.Errorf("plan-only posture not surfaced to the model: %s", res.Output)
	}

	// No browser configured: the line reads "none" rather than being silently absent, so the agent
	// can tell "no browser" apart from "this surface does not report posture".
	none := &Context{Workspace: "/w"}
	res2, err := tool.Execute(context.Background(), "{}", none)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(res2.Output, "Browser Actuation: none") {
		t.Errorf("absent browser should report none: %s", res2.Output)
	}
}

// The tool's own description must advertise what it now reports, or the model has no reason to call it
// before planning a page-acting task. A capability the model cannot discover is not a capability.
func TestRuntimeContext_DescriptionMentionsActuation(t *testing.T) {
	d := (&RuntimeContextTool{}).Description()
	if !strings.Contains(strings.ToLower(d), "actuation") {
		t.Errorf("description does not mention the actuation posture it reports: %q", d)
	}
}
