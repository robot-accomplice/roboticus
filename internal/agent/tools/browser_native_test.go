package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/browser"
)

type mockActuator struct {
	started int
	actions []*browser.BrowserAction
	result  browser.ActionResult
}

func (m *mockActuator) Start() error { m.started++; return nil }
func (m *mockActuator) Execute(_ context.Context, a *browser.BrowserAction) browser.ActionResult {
	m.actions = append(m.actions, a)
	return m.result
}

// TestBrowserTools_NilActuatorDegradesGracefully proves the browser tools return a clear
// message (not an error) when no browser is configured, so a build/config without one
// never breaks a turn.
func TestBrowserTools_NilActuatorDegradesGracefully(t *testing.T) {
	out, err := (&BrowserNavigateTool{}).Execute(context.Background(), `{"url":"https://x"}`, &Context{})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !strings.Contains(out.Output, "not available") {
		t.Fatalf("nil actuator should degrade gracefully, got %q", out.Output)
	}
}

// TestBrowserNavigate_DispatchesAction proves the tool lazy-starts the browser and
// dispatches the correct action.
func TestBrowserNavigate_DispatchesAction(t *testing.T) {
	m := &mockActuator{result: browser.ActionResult{Success: true, Data: json.RawMessage(`{"url":"https://example.com"}`)}}
	out, err := (&BrowserNavigateTool{}).Execute(context.Background(), `{"url":"https://example.com"}`, &Context{Browser: m})
	if err != nil {
		t.Fatal(err)
	}
	if m.started != 1 {
		t.Fatalf("browser must be lazy-started before use, started=%d", m.started)
	}
	if len(m.actions) != 1 || m.actions[0].Kind != browser.ActionNavigate || m.actions[0].URL != "https://example.com" {
		t.Fatalf("navigate action not dispatched: %+v", m.actions)
	}
	if !strings.Contains(out.Output, "Navigated to https://example.com") {
		t.Fatalf("output = %q", out.Output)
	}
}

// TestBrowserTools_RiskTiers pins the risk classification: read-tier tools are caution,
// mutating tools are dangerous (so they route through the approval gate).
func TestBrowserTools_RiskTiers(t *testing.T) {
	dangerous := []Tool{&BrowserClickTool{}, &BrowserTypeTool{}, &BrowserEvaluateTool{}}
	for _, tool := range dangerous {
		if tool.Risk() != RiskDangerous {
			t.Fatalf("%s must be RiskDangerous (approval-gateable)", tool.Name())
		}
	}
	caution := []Tool{&BrowserNavigateTool{}, &BrowserReadPageTool{}, &BrowserScreenshotTool{}}
	for _, tool := range caution {
		if tool.Risk() != RiskCaution {
			t.Fatalf("%s must be RiskCaution", tool.Name())
		}
	}
}

// TestBrowserAction_FailureSurfaced proves a failed browser action surfaces its reason
// to the model rather than a silent success.
func TestBrowserAction_FailureSurfaced(t *testing.T) {
	m := &mockActuator{result: browser.ActionResult{Success: false, Error: "element not found"}}
	out, _ := (&BrowserClickTool{}).Execute(context.Background(), `{"selector":"#x"}`, &Context{Browser: m})
	if !strings.Contains(out.Output, "failed") || !strings.Contains(out.Output, "element not found") {
		t.Fatalf("failure must surface: %q", out.Output)
	}
}
