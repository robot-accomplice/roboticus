package agent

import (
	"testing"

	"kopos/internal/llm"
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
