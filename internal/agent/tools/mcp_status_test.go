package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/mcp"
)

type fakeStatusProvider struct{ statuses []mcp.ServerStatus }

func (f fakeStatusProvider) Statuses() []mcp.ServerStatus { return f.statuses }

func TestMcpStatusTool_ReportsNeedsAuthAndConnected(t *testing.T) {
	servers := []core.MCPServerEntry{
		{Name: "notion", Enabled: true, OAuth: true},  // OAuth, not connected -> needs auth
		{Name: "filesystem", Enabled: true},           // connected
		{Name: "weather", Enabled: true},              // non-OAuth, not connected, error
		{Name: "legacy", Enabled: false, OAuth: true}, // disabled -> not flagged for auth
	}
	provider := fakeStatusProvider{statuses: []mcp.ServerStatus{
		{Name: "filesystem", Connected: true, ToolCount: 4},
		{Name: "weather", Connected: false, Error: "dial tcp: refused"},
	}}
	tool := NewMcpStatusTool(servers, provider)

	res, err := tool.Execute(context.Background(), "{}", nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	out := res.Output

	if !strings.Contains(out, "notion") || !strings.Contains(out, "roboticus mcp auth notion") {
		t.Errorf("OAuth-unconnected server must be flagged for `mcp auth`, got:\n%s", out)
	}
	if !strings.Contains(out, "filesystem: connected (4 tools)") {
		t.Errorf("connected server must show tool count, got:\n%s", out)
	}
	if !strings.Contains(out, "weather: NOT connected (error: dial tcp: refused)") {
		t.Errorf("non-OAuth unconnected server must show the error, got:\n%s", out)
	}
	if strings.Contains(out, "roboticus mcp auth legacy") {
		t.Errorf("a disabled server must not be flagged for auth, got:\n%s", out)
	}
	if !strings.Contains(out, "Needs authorization: notion") {
		t.Errorf("summary must list needs-auth servers, got:\n%s", out)
	}
}

func TestMcpStatusTool_NoServersConfigured(t *testing.T) {
	tool := NewMcpStatusTool(nil, nil)
	res, err := tool.Execute(context.Background(), "{}", nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(res.Output, "No MCP servers are configured") {
		t.Errorf("empty config must say so, got: %q", res.Output)
	}
}
