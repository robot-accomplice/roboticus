package tools

import (
	"context"
	"strings"
	"testing"
)

func TestIntrospectionTool_SubagentsStructuredSummary_KOP40(t *testing.T) {
	t.Run("groups registered subagent tools across all three aspects", func(t *testing.T) {
		tool := NewIntrospectionTool("Roboticus", "1.8.0", func() []string {
			return []string{
				"read_file",
				"orchestrate-subagents",
				"compose-subagent",
				"retry-task",
				"list-subagent-roster",
				"get_subagent_status",
			}
		})

		for _, params := range []string{`{"aspect":"all"}`, `{"aspect":"subagents"}`} {
			res, err := tool.Execute(context.Background(), params, &Context{})
			if err != nil {
				t.Fatalf("Execute(%s): %v", params, err)
			}
			for _, want := range []string{
				"## Subagent Functionality",
				"Creation & Orchestration: orchestrate-subagents, compose-subagent, retry-task",
				"Roles & Roster Discovery: list-subagent-roster",
				"Status & Lifecycle Management: get_subagent_status",
			} {
				if !strings.Contains(res.Output, want) {
					t.Errorf("params=%s output missing %q:\n%s", params, want, res.Output)
				}
			}
		}
	})

	t.Run("reports absence truthfully when no subagent tools are registered", func(t *testing.T) {
		tool := NewIntrospectionTool("Roboticus", "1.8.0", func() []string {
			return []string{"read_file", "write_file"}
		})
		res, err := tool.Execute(context.Background(), `{"aspect":"subagents"}`, &Context{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !strings.Contains(res.Output, "No subagent tools are currently registered") {
			t.Fatalf("expected truthful absence notice, got:\n%s", res.Output)
		}
	})
}
