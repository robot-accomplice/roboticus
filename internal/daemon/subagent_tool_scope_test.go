package daemon

import (
	"context"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

func scopeDef(name string) llm.ToolDef {
	return llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: name}}
}

func offeredNames(cb *agent.ContextBuilder) map[string]bool {
	out := map[string]bool{}
	for _, d := range cb.Tools() {
		out[d.Function.Name] = true
	}
	return out
}

// EXPOSURE layer: the defs offered to a scoped subagent exclude every tool outside its
// allow-list, while an agent without a list is offered the full selected surface.
func TestBuildAgentContext_ScopedSubagentOffersOnlyAllowedTools(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	repo := db.NewSubagentCompositionRepository(store)
	for name, allowed := range map[string][]string{"scoped": {"read_file"}, "open": nil} {
		if _, _, err := repo.Upsert(ctx, db.SubagentSpec{Name: name, Model: "m", Role: "subagent", Enabled: true, AllowedTools: allowed}); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	surface := []llm.ToolDef{scopeDef("read_file"), scopeDef("mail_send")}

	build := func(agentID string) map[string]bool {
		sess := session.New("s-"+agentID, agentID, agentID)
		sess.AddUserMessage("hi")
		sess.SetSelectedToolDefs(append([]llm.ToolDef(nil), surface...))
		sess.SetCatalogToolNames([]string{"mail_send", "read_file"})
		cb := buildAgentContext(ctx, sess, store, agent.NewToolRegistry(), nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{AgentName: agentID}, nil, nil, false)
		got := offeredNames(cb)
		if agentID == "scoped" {
			for _, n := range sess.CatalogToolNames() {
				if n == "mail_send" {
					t.Error("disallowed tool still in the session catalog band")
				}
			}
			for _, d := range sess.SelectedToolDefs() {
				if d.Function.Name == "mail_send" {
					t.Error("disallowed tool still in the session selected set")
				}
			}
		}
		return got
	}

	scoped := build("scoped")
	if !scoped["read_file"] || scoped["mail_send"] {
		t.Errorf("scoped subagent offered %v, want only read_file", scoped)
	}
	open := build("open")
	if !open["read_file"] || !open["mail_send"] {
		t.Errorf("unscoped subagent offered %v, want the full surface", open)
	}
}

// CLI-path validator: builtins pass, an arbitrary unknown name fails, and the MCP prefix
// exemption applies only to a server the config names.
func TestToolNameValidatorFromBuiltins(t *testing.T) {
	names := BuiltinToolNames(&core.Config{})
	if len(names) == 0 {
		t.Fatal("no builtin tool names; the validator would reject everything")
	}
	plain := ToolNameValidatorFromBuiltins(&core.Config{})
	if err := plain(names[0]); err != nil {
		t.Errorf("builtin %q rejected: %v", names[0], err)
	}
	if err := plain("definitely_not_a_tool"); err == nil {
		t.Error("unknown name accepted")
	}
	if err := plain("mcp__docs__search"); err == nil {
		t.Error("with no MCP servers configured there must be no exemption")
	}

	cfg := &core.Config{}
	cfg.MCP.Servers = []core.MCPServerEntry{{Name: "docs"}}
	withMCP := ToolNameValidatorFromBuiltins(cfg)
	if err := withMCP("mcp__docs__search"); err != nil {
		t.Errorf("tool under a configured MCP server rejected: %v", err)
	}
	if err := withMCP("mcp__other__search"); err == nil {
		t.Error("tool under an unconfigured MCP server accepted")
	}
	if err := withMCP("mcp__docs__"); err == nil {
		t.Error("bare server prefix with no tool name accepted")
	}
}
