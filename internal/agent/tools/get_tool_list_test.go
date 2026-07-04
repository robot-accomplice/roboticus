package tools

import (
	"context"
	"strings"
	"testing"
)

// get_tool_list is the ACTIVE discovery counterpart to the passive injected catalog:
// it must list the available tools (name + description), filter by an optional query,
// say so plainly when nothing matches, and degrade gracefully when the hook is unwired.
func TestGetToolListTool_Execute(t *testing.T) {
	all := []ToolCatalogEntry{
		{Name: "bash", Description: "run a shell command"},
		{Name: "read_file", Description: "read a file"},
	}
	tctx := &Context{ListTools: func(query string) []ToolCatalogEntry {
		if query == "" {
			return all
		}
		var out []ToolCatalogEntry
		for _, e := range all {
			if strings.Contains(e.Name, query) || strings.Contains(e.Description, query) {
				out = append(out, e)
			}
		}
		return out
	}}
	tool := &GetToolListTool{}

	res, _ := tool.Execute(context.Background(), `{}`, tctx)
	if !strings.Contains(res.Output, "bash") || !strings.Contains(res.Output, "read_file") {
		t.Fatalf("no-query must list all tools; got %q", res.Output)
	}
	res, _ = tool.Execute(context.Background(), `{"query":"bash"}`, tctx)
	if !strings.Contains(res.Output, "bash") || strings.Contains(res.Output, "read_file") {
		t.Fatalf("query must filter the list; got %q", res.Output)
	}
	res, _ = tool.Execute(context.Background(), `{"query":"nope"}`, tctx)
	if !strings.Contains(res.Output, "No tools match") {
		t.Fatalf("a non-matching query must say so; got %q", res.Output)
	}
	res, _ = tool.Execute(context.Background(), `{}`, &Context{})
	if !strings.Contains(res.Output, "unavailable") {
		t.Fatalf("an unwired ListTools must degrade gracefully; got %q", res.Output)
	}
}
