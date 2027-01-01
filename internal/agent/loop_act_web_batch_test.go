package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

type countingBrowserTool struct {
	name  string
	calls int
}

func (c *countingBrowserTool) Name() string        { return c.name }
func (c *countingBrowserTool) Description() string { return c.name }
func (c *countingBrowserTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (c *countingBrowserTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (c *countingBrowserTool) Execute(_ context.Context, _ string, _ *ToolContext) (*ToolResult, error) {
	c.calls++
	return &ToolResult{Output: "ok:" + c.name}, nil
}

// TestLoopAct_DefersWebActuationsAfterBrowserClickInSameBatch verifies KOP-82:
// filling multiple fields BEFORE a click runs in one batch, but any browser
// actuation AFTER a browser_click in the same batch is deferred until
// browser_read_page observes the updated page.
func TestLoopAct_DefersWebActuationsAfterBrowserClickInSameBatch(t *testing.T) {
	typeTool := &countingBrowserTool{name: "browser_type"}
	clickTool := &countingBrowserTool{name: "browser_click"}
	readTool := &countingBrowserTool{name: "browser_read_page"}

	reg := NewToolRegistry()
	reg.Register(typeTool)
	reg.Register(clickTool)
	reg.Register(readTool)

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     &mockCompleter{},
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("kop-82-batch", "agent-1", "TestBot")
	sess.AddUserMessage("fill and submit")
	sess.AddAssistantMessage("", []llm.ToolCall{
		{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: "browser_type", Arguments: `{"ref":"e1","text":"Ada"}`}},
		{ID: "c2", Type: "function", Function: llm.ToolCallFunc{Name: "browser_click", Arguments: `{"ref":"e2"}`}},
		{ID: "c3", Type: "function", Function: llm.ToolCallFunc{Name: "browser_type", Arguments: `{"ref":"e3","text":"blind"}`}},
		{ID: "c4", Type: "function", Function: llm.ToolCallFunc{Name: "browser_click", Arguments: `{"ref":"e4"}`}},
	})

	if _, err := loop.act(context.Background(), sess); err != nil {
		t.Fatalf("act: %v", err)
	}
	if typeTool.calls != 1 {
		t.Fatalf("browser_type calls = %d, want 1 (pre-click fill allowed, post-click fill deferred)", typeTool.calls)
	}
	if clickTool.calls != 1 {
		t.Fatalf("browser_click calls = %d, want 1 (second blind click must be deferred)", clickTool.calls)
	}

	var deferred int
	for _, msg := range sess.Messages() {
		if msg.Role == "tool" && strings.Contains(msg.Content, "read page first") {
			deferred++
		}
	}
	if deferred != 2 {
		t.Fatalf("expected 2 deferred post-click tool results, got %d", deferred)
	}
}
