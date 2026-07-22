package pipeline

import (
	"testing"
)

func TestGuardContext_HasIntent(t *testing.T) {
	ctx := &GuardContext{Intents: []string{"execution", "tool_request"}}
	if !ctx.HasIntent("execution") {
		t.Error("should find execution intent")
	}
	if ctx.HasIntent("conversation") {
		t.Error("should not find conversation intent")
	}
}

func TestGuardContext_HasToolResult(t *testing.T) {
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "bash", Output: "ok"},
			{ToolName: "read_file", Output: "content"},
		},
	}
	if !ctx.HasToolResult("bash") {
		t.Error("should find bash tool result")
	}
	if ctx.HasToolResult("web_search") {
		t.Error("should not find web_search tool result")
	}
}

func TestToolResultSignalsFailure_HTTPErrorStatus(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want bool
	}{
		{
			name: "http 404 status line",
			out:  "HTTP/1.1 404 Not Found\nServer: cloudflare\n",
			want: true,
		},
		{
			name: "http 500 compact status line",
			out:  "HTTP 500 Internal Server Error\n",
			want: true,
		},
		{
			name: "http 200 remains success",
			out:  "HTTP 200 200 OK\nContent-Type: text/html\n<html>ok</html>",
			want: false,
		},
		{
			name: "killed tool process is failure",
			out:  "signal: killed",
			want: true,
		},
		{
			name: "plain text unchanged",
			out:  "retrieved page body without explicit status",
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := toolResultSignalsFailure(ToolResultEntry{ToolName: "ghola", Output: tc.out})
			if got != tc.want {
				t.Fatalf("toolResultSignalsFailure() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestApplyFullWithContext_ContextualGuard(t *testing.T) {
	chain := NewGuardChain(&ModelIdentityTruthGuard{})
	ctx := &GuardContext{
		Intents:       []string{"model_identity"},
		AgentName:     "TestBot",
		ResolvedModel: "test-model",
	}
	result := chain.ApplyFullWithContext("I am a large language model.", ctx)
	if result.Content == "I am a large language model." {
		t.Error("should have rewritten content")
	}
}

func TestApplyFullWithContext_BasicGuard(t *testing.T) {
	chain := NewGuardChain(&EmptyResponseGuard{})
	result := chain.ApplyFullWithContext("", nil)
	if len(result.Violations) == 0 {
		t.Error("empty response should trigger violation")
	}
}

func TestApplyFullWithContext_NilContext(t *testing.T) {
	chain := NewGuardChain(&SubagentClaimGuard{})

	// A nil context means the contextual guard has nothing to check against, so it must fall back to
	// the basic Check and PASS. The previous body computed the condition and then discarded it
	// (`if !result.RetryRequested { _ = result }`), so a guard that started blocking every turn on a
	// nil context -- which is the boot-time and background-task shape -- would not have been noticed.
	result := chain.ApplyFullWithContext("Let me delegate this.", nil)

	if result.RetryRequested {
		t.Errorf("the guard requested a retry with a nil context: %v", result.Violations)
	}
	if result.Blocked {
		t.Errorf("the guard BLOCKED with a nil context: %s", result.BlockReason)
	}
}

func TestFullGuardChain_Length(t *testing.T) {
	chain := FullGuardChain()
	if len(chain.guards) != 15 {
		t.Errorf("full chain has %d guards, want 15", len(chain.guards))
	}
}

func TestStreamGuardChain_Length(t *testing.T) {
	chain := StreamGuardChain()
	// Streaming chain includes output-contract protection in addition to the
	// lightweight truth/behavior guards.
	if len(chain.guards) != 3 {
		t.Errorf("stream chain has %d guards, want 3", len(chain.guards))
	}
}
