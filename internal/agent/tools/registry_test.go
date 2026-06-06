package tools

import (
	"context"
	"encoding/json"
	"testing"
)

func TestRegistry_RegisterAndGet(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&EchoTool{})

	tool := reg.Get("echo")
	if tool == nil {
		t.Fatal("should find echo tool")
	}
	if tool.Name() != "echo" {
		t.Errorf("name = %s", tool.Name())
	}
}

func TestRegistry_Get_NotFound(t *testing.T) {
	reg := NewRegistry()
	tool := reg.Get("nonexistent")
	if tool != nil {
		t.Error("should return nil for missing tool")
	}
}

func TestRegistry_List(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&EchoTool{})
	reg.Register(&ReadFileTool{})

	tools := reg.List()
	if len(tools) != 2 {
		t.Errorf("tools = %d, want 2", len(tools))
	}
}

func TestRegistry_Names(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&EchoTool{})
	reg.Register(&BashTool{})

	names := reg.Names()
	if len(names) != 2 {
		t.Errorf("names = %d, want 2", len(names))
	}
}

func TestRegistry_ToolDefs(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&EchoTool{})
	reg.Register(&RuntimeContextTool{})

	defs := reg.ToolDefs()
	if len(defs) != 2 {
		t.Errorf("defs = %d, want 2", len(defs))
	}
	for _, d := range defs {
		if d.Function.Name == "" {
			t.Error("def function name should not be empty")
		}
	}
}

func TestRegistry_PreservesRegistrationOrderAcrossSurfaces(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&RuntimeContextTool{})
	reg.Register(&EchoTool{})
	reg.Register(&BashTool{})

	names := reg.Names()
	want := []string{"get_runtime_context", "echo", "bash"}
	if len(names) != len(want) {
		t.Fatalf("Names len = %d, want %d", len(names), len(want))
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("Names[%d] = %q, want %q", i, names[i], want[i])
		}
	}

	defs := reg.ToolDefs()
	for i := range want {
		if defs[i].Function.Name != want[i] {
			t.Fatalf("ToolDefs[%d] = %q, want %q", i, defs[i].Function.Name, want[i])
		}
	}

	descs := reg.Descriptors()
	for i := range want {
		if descs[i].Name != want[i] {
			t.Fatalf("Descriptors[%d] = %q, want %q", i, descs[i].Name, want[i])
		}
	}
}

func TestRegistry_UnregisterRemovesFromStableOrder(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&EchoTool{})
	reg.Register(&BashTool{})
	reg.Register(&RuntimeContextTool{})

	reg.Unregister("bash")

	names := reg.Names()
	want := []string{"echo", "get_runtime_context"}
	if len(names) != len(want) {
		t.Fatalf("Names len = %d, want %d", len(names), len(want))
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("Names[%d] = %q, want %q", i, names[i], want[i])
		}
	}
}

func TestRegistry_Get_IntrospectionAlias(t *testing.T) {
	reg := NewRegistry()
	base := NewIntrospectionTool("roboticus", "0.1.0", reg.Names)
	reg.Register(base)
	reg.Register(NewIntrospectionAliasTool("introspection", base))

	tool := reg.Get("introspection")
	if tool == nil {
		t.Fatal("should find introspection alias")
	}
	if tool.Name() != "introspection" {
		t.Fatalf("alias name = %q", tool.Name())
	}

	canonical := reg.Get("introspect")
	if canonical == nil {
		t.Fatal("should find canonical introspection tool")
	}
	if canonical == tool {
		t.Fatal("alias lookup should not replace canonical tool instance")
	}
}

func TestMemoryRecallFloor_IsFirstClassRegardlessOfConfig(t *testing.T) {
	floor := MemoryRecallFloor()
	for _, want := range []string{"recall_memory", "get_memory_stats"} {
		found := false
		for _, n := range floor {
			if n == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("%q must be in the memory-recall floor", want)
		}
	}
}

func TestRegistryDefFor_BuildsSchemaCarryingDef(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&EchoTool{})

	def := reg.DefFor("echo")
	if def.Function.Name != "echo" {
		t.Fatalf("DefFor name = %q, want %q", def.Function.Name, "echo")
	}
	if def.Function.Parameters == nil {
		t.Fatal("DefFor parameters should not be nil")
	}
	if def.Type != "function" {
		t.Fatalf("DefFor type = %q, want \"function\"", def.Type)
	}
}

func TestRegistryDefFor_UnknownToolReturnsZeroValue(t *testing.T) {
	reg := NewRegistry()

	def := reg.DefFor("does_not_exist")
	if def.Function.Name != "" {
		t.Fatalf("DefFor unknown tool name = %q, want empty", def.Function.Name)
	}
}

// namedStubTool is a minimal Tool with a configurable name for registry tests.
type namedStubTool struct{ name string }

func (s *namedStubTool) Name() string        { return s.name }
func (s *namedStubTool) Description() string { return "stub" }
func (s *namedStubTool) Risk() RiskLevel     { return RiskSafe }
func (s *namedStubTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (s *namedStubTool) Execute(context.Context, string, *Context) (*Result, error) {
	return &Result{Output: "ok"}, nil
}

// TestRegistryResolveName_BareMCPSuffix verifies registry name resolution maps a
// bare name to the unique namespaced MCP tool (exact match wins; ambiguous and
// unknown both resolve to empty so request_tools never hydrates the wrong tool).
func TestRegistryResolveName_BareMCPSuffix(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&namedStubTool{name: "mcp__playwright__browser_navigate"})
	reg.Register(&namedStubTool{name: "http_fetch"})

	if got := reg.ResolveName("browser_navigate"); got != "mcp__playwright__browser_navigate" {
		t.Fatalf("bare MCP name should resolve to namespaced, got %q", got)
	}
	if got := reg.ResolveName("http_fetch"); got != "http_fetch" {
		t.Fatalf("exact name must resolve to itself, got %q", got)
	}
	if got := reg.ResolveName("does_not_exist"); got != "" {
		t.Fatalf("unknown must resolve to empty, got %q", got)
	}
	reg.Register(&namedStubTool{name: "mcp__other__browser_navigate"})
	if got := reg.ResolveName("browser_navigate"); got != "" {
		t.Fatalf("ambiguous bare name must resolve to empty (refuse to guess), got %q", got)
	}
}

func TestMemoryRecallFloor_NoSearchMemories(t *testing.T) {
	found := false
	for _, n := range memoryRecallFloor {
		if n == "search_memories" {
			t.Fatalf("search_memories must be retired from the recall floor")
		}
		if n == "recall_memory" {
			found = true
		}
	}
	if !found {
		t.Fatalf("recall_memory must remain in the floor")
	}
}
