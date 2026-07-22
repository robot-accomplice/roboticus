package tools

import (
	"context"
	"encoding/json"
	"testing"

	"roboticus/internal/mcp"
)

// McpBridgeTool must satisfy Tool. This is a COMPILE-TIME assertion, which is what it always was --
// it previously lived inside a Test function whose body was this same line, so it could not fail at
// runtime while reporting as a passing test. Stated here it fails the build, which is stronger.
var _ Tool = (*McpBridgeTool)(nil)

// TestMcpBridgeTool_Accessors verifies Name, Description, Risk, ParameterSchema.
func TestMcpBridgeTool_Accessors(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`)
	bt := &McpBridgeTool{
		name:        "search",
		description: "Search the web",
		schema:      schema,
		risk:        RiskCaution,
		serverName:  "brave",
	}

	if bt.Name() != "search" {
		t.Errorf("Name() = %q, want %q", bt.Name(), "search")
	}
	if bt.Description() != "Search the web" {
		t.Errorf("Description() = %q, want %q", bt.Description(), "Search the web")
	}
	if bt.Risk() != RiskCaution {
		t.Errorf("Risk() = %v, want %v", bt.Risk(), RiskCaution)
	}
	if string(bt.ParameterSchema()) != string(schema) {
		t.Errorf("ParameterSchema() mismatch")
	}
}

// TestRegisterMCPTools_EmptyManager verifies 0 tools with no connections.
func TestRegisterMCPTools_EmptyManager(t *testing.T) {
	registry := NewRegistry()
	manager := mcp.NewConnectionManager()

	count := RegisterMCPTools(registry, manager)
	if count != 0 {
		t.Errorf("RegisterMCPTools() = %d, want 0", count)
	}
	if len(registry.List()) != 0 {
		t.Errorf("registry.List() has %d tools, want 0", len(registry.List()))
	}
}

// TestRegisterMCPTools_NilManager verifies 0 tools with nil manager.
func TestRegisterMCPTools_NilManager(t *testing.T) {
	registry := NewRegistry()

	count := RegisterMCPTools(registry, nil)
	if count != 0 {
		t.Errorf("RegisterMCPTools(nil) = %d, want 0", count)
	}
}

func TestSyncMCPTools_RemovesDisconnectedServerTools(t *testing.T) {
	registry := NewRegistry()
	registry.Register(&McpBridgeTool{
		name:        "echo",
		description: "echo",
		schema:      json.RawMessage(`{"type":"object"}`),
		risk:        RiskCaution,
		serverName:  "srv",
	})

	count := SyncMCPTools(registry, mcp.NewConnectionManager())
	if count != 0 {
		t.Fatalf("SyncMCPTools() = %d, want 0", count)
	}
	if got := registry.Get("echo"); got != nil {
		t.Fatalf("registry.Get(echo) = %T, want nil after sync pruning", got)
	}
}

// TestMcpBridgeTool_ServerToolNameUsesRawName verifies the bridge calls the MCP
// server with the RAW tool name, not the namespaced registry name — otherwise the
// server (which only knows e.g. "browser_navigate") would reject the call.
func TestMcpBridgeTool_ServerToolNameUsesRawName(t *testing.T) {
	bt := &McpBridgeTool{name: "mcp__playwright__browser_navigate", toolName: "browser_navigate"}
	if got := bt.serverToolName(); got != "browser_navigate" {
		t.Fatalf("serverToolName() = %q, want raw browser_navigate", got)
	}
	// Legacy bridge without a separate raw name falls back to name.
	legacy := &McpBridgeTool{name: "search"}
	if got := legacy.serverToolName(); got != "search" {
		t.Fatalf("serverToolName() legacy = %q, want search", got)
	}
}

// recordingCaller records the tool name passed to CallTool.
type recordingCaller struct{ gotTool string }

func (r *recordingCaller) CallTool(_ context.Context, _, toolName string, _ []byte) (*mcp.ToolCallResult, error) {
	r.gotTool = toolName
	return &mcp.ToolCallResult{Content: "ok"}, nil
}

// TestMcpBridgeTool_ExecuteCallsServerWithRawName closes the end-to-end gap: it
// proves Execute dispatches to the MCP server with the RAW tool name, even though
// the registry/model-facing name is namespaced. Without this, a namespaced name
// would be sent to the server, which only knows the raw name, and every MCP call
// would fail. Deterministic — independent of the model's tool choice.
func TestMcpBridgeTool_ExecuteCallsServerWithRawName(t *testing.T) {
	rec := &recordingCaller{}
	bt := &McpBridgeTool{
		name:       "mcp__playwright__browser_navigate",
		toolName:   "browser_navigate",
		serverName: "playwright",
		manager:    rec,
	}
	if _, err := bt.Execute(context.Background(), `{"url":"https://example.com"}`, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if rec.gotTool != "browser_navigate" {
		t.Fatalf("CallTool received %q, want raw 'browser_navigate' (not the namespaced registry name)", rec.gotTool)
	}
}
