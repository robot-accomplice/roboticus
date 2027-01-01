package agent

import (
	"testing"

	"roboticus/internal/llm"
)

func TestFormatToolCallProgressStatus(t *testing.T) {
	cases := []struct {
		name string
		call llm.ToolCall
		want string
	}{
		{
			name: "read_file uses basename",
			call: llm.ToolCall{Function: llm.ToolCallFunc{Name: "read_file", Arguments: `{"path":"/Users/operator/code/outrider/kopos-engine/internal/pipeline/action_gate.go"}`}},
			want: "Reading action_gate.go…",
		},
		{
			name: "list_directory uses dir basename",
			call: llm.ToolCall{Function: llm.ToolCallFunc{Name: "list_directory", Arguments: `{"path":"/Users/operator/code/outrider/kopos-engine/internal/pipeline"}`}},
			want: "Inspecting pipeline…",
		},
		{
			name: "recall_memory",
			call: llm.ToolCall{Function: llm.ToolCallFunc{Name: "recall_memory", Arguments: `{"query":"foo"}`}},
			want: "Checking memory…",
		},
		{
			name: "generic humanized tool",
			call: llm.ToolCall{Function: llm.ToolCallFunc{Name: "list_mail_folders", Arguments: `{}`}},
			want: "Running list mail folders…",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatToolCallProgressStatus([]llm.ToolCall{tc.call}); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestToolCallProgressStatus_SilentToolCallModelSuppressesReasoningSpillover(t *testing.T) {
	calls := []llm.ToolCall{{
		Function: llm.ToolCallFunc{Name: "get_tool_list", Arguments: `{"query":"runtime context"}`},
	}}
	spilled := "`? Let's try to find `ARCHITECTURE.md`... Wait, the user is asking..."
	got := toolCallProgressStatus("gemma-4-26B-A4B-it-uncensored-heretic.i1-IQ4_XS.gguf", "llama-cpp/gemma-4-26B", spilled, calls)
	if got == spilled {
		t.Fatalf("silent_tool_calls model leaked reasoning spillover to live progress: %q", got)
	}
	if got != "Running get tool list…" {
		t.Fatalf("got %q, want deterministic tool progress label %q", got, "Running get tool list…")
	}

	// Non-silent models still pass through their intentional narration.
	if gotCloud := toolCallProgressStatus("claude-sonnet-4-5", "anthropic/claude-sonnet-4-5", "Checking pipeline stages.", calls); gotCloud != "Checking pipeline stages." {
		t.Fatalf("non-silent model narration = %q, want %q", gotCloud, "Checking pipeline stages.")
	}
}
