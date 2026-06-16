// Code organization: test file split by responsibility (~500-line cap).
package tools

import (
	"encoding/json"
	"testing"
)

// ---------------------------------------------------------------------------
// McpServerRegistry
// ---------------------------------------------------------------------------

func TestMcpServerRegistry_RegisterAndGet(t *testing.T) {
	reg := NewMcpServerRegistry()

	td := &McpToolDescriptor{
		Name:        "test_tool",
		Description: "A test tool",
		InputSchema: json.RawMessage(`{"type":"object"}`),
	}
	reg.RegisterTool(td)

	got := reg.GetTool("test_tool")
	if got == nil {
		t.Fatal("tool should be found")
	}
	if got.Name != "test_tool" {
		t.Errorf("name = %q", got.Name)
	}
	if got.Description != "A test tool" {
		t.Errorf("description = %q", got.Description)
	}
}

func TestMcpServerRegistry_GetTool_NotFound(t *testing.T) {
	reg := NewMcpServerRegistry()
	if reg.GetTool("missing") != nil {
		t.Error("expected nil for missing tool")
	}
}

func TestMcpServerRegistry_ListTools(t *testing.T) {
	reg := NewMcpServerRegistry()
	reg.RegisterTool(&McpToolDescriptor{Name: "a"})
	reg.RegisterTool(&McpToolDescriptor{Name: "b"})

	tools := reg.ListTools()
	if len(tools) != 2 {
		t.Errorf("expected 2 tools, got %d", len(tools))
	}
}

func TestMcpServerRegistry_ToolCount(t *testing.T) {
	reg := NewMcpServerRegistry()
	if reg.ToolCount() != 0 {
		t.Errorf("expected 0, got %d", reg.ToolCount())
	}
	reg.RegisterTool(&McpToolDescriptor{Name: "x"})
	if reg.ToolCount() != 1 {
		t.Errorf("expected 1, got %d", reg.ToolCount())
	}
}

func TestMcpServerRegistry_Resources(t *testing.T) {
	reg := NewMcpServerRegistry()

	res := &McpResource{
		URI:         "memory://facts",
		Name:        "facts",
		Description: "Agent facts",
		MimeType:    "application/json",
	}
	reg.RegisterResource(res)

	got := reg.GetResource("memory://facts")
	if got == nil {
		t.Fatal("resource should be found")
	}
	if got.Name != "facts" {
		t.Errorf("name = %q", got.Name)
	}

	if reg.GetResource("missing") != nil {
		t.Error("expected nil for missing resource")
	}

	list := reg.ListResources()
	if len(list) != 1 {
		t.Errorf("expected 1, got %d", len(list))
	}

	if reg.ResourceCount() != 1 {
		t.Errorf("expected 1, got %d", reg.ResourceCount())
	}
}

func TestRegistry_ExportToMcp(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&EchoTool{})
	reg.Register(&BashTool{})

	mcp := reg.ExportToMcp()
	if mcp.ToolCount() != 2 {
		t.Errorf("expected 2 tools, got %d", mcp.ToolCount())
	}

	echo := mcp.GetTool("echo")
	if echo == nil {
		t.Fatal("echo tool should exist in MCP registry")
	}
	if echo.Description == "" {
		t.Error("description should not be empty")
	}
}

// ---------------------------------------------------------------------------
// Registry overwrite behavior
// ---------------------------------------------------------------------------

func TestRegistry_RegisterOverwrite(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&EchoTool{})
	reg.Register(&EchoTool{}) // overwrite
	if len(reg.List()) != 1 {
		t.Errorf("expected 1 tool after overwrite, got %d", len(reg.List()))
	}
}
