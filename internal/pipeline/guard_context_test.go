package pipeline

import (
	"roboticus/internal/db"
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

// TestToolResultSignalsFailure_TrustsTheExecutorNotTheProse pins the reason the
// predicate exists at all: whether a tool CALL failed is a fact the executor
// already established and handed to Session.AddToolResult as isError. Re-deriving
// it by grepping the tool's output for words like "failed" reclassifies a success
// as a failure whenever the ARTIFACT being produced legitimately contains those
// words -- measured on a CODING prompt, where the output is Go source and the
// guard chain destroyed a correct answer on the strength of an error-handling
// branch in the generated code.
//
// The call outcome must therefore come from CallFailed and nothing else. Payload
// inspection survives only where it is TYPED (a parsed HTTP status line, the
// policy/sandbox denial marker set), because those answer a different question:
// the call succeeded, but the thing it retrieved is itself a failure.
func TestToolResultSignalsFailure_TrustsTheExecutorNotTheProse(t *testing.T) {
	goSourceContainingFailureWords := "func load(p string) ([]byte, error) {\n" +
		"\tb, err := os.ReadFile(p)\n" +
		"\tif err != nil {\n" +
		"\t\treturn nil, fmt.Errorf(\"failed to read %s: %w\", p, err)\n" +
		"\t}\n" +
		"\treturn b, nil\n}"

	cases := []struct {
		name       string
		entry      ToolResultEntry
		want       bool
		wantReason string
	}{
		{
			name:       "successful write of Go source that mentions failure",
			entry:      ToolResultEntry{ToolName: "write_file", Output: goSourceContainingFailureWords},
			want:       false,
			wantReason: "the executor recorded success; the words belong to the artifact, not to the call",
		},
		{
			name:       "executor-reported call failure with innocuous output",
			entry:      ToolResultEntry{ToolName: "write_file", Output: "wrote 0 bytes", CallFailed: true},
			want:       true,
			wantReason: "the executor is authoritative even when the output reads as benign",
		},
		{
			// Previously detected by matching the literal "signal: killed" in the output.
			// agenttools.ExecKillOutcome already classifies a signalled process from a typed
			// exec.ExitError and dropped that same literal for being fragile across Go
			// versions and runner wording, so the tool result arrives already marked failed.
			name:       "tool process killed by a signal",
			entry:      ToolResultEntry{ToolName: "bash", Output: "signal: killed", CallFailed: true},
			want:       true,
			wantReason: "a killed process is typed upstream and reaches the session as an error",
		},
		{
			name:       "successful fetch of an HTTP error page",
			entry:      ToolResultEntry{ToolName: "http_fetch", Output: "HTTP/1.1 404 Not Found\nServer: cloudflare\n"},
			want:       true,
			wantReason: "the call succeeded but the retrieved resource is typed as an error",
		},
		{
			name:       "successful call returning a policy denial",
			entry:      ToolResultEntry{ToolName: "bash", Output: "Policy denied: requires operator authority", Status: db.ToolCallStatusDenied},
			want:       true,
			wantReason: "a denial is a typed refusal, not free-text prose matching",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := toolResultSignalsFailure(tc.entry); got != tc.want {
				t.Fatalf("toolResultSignalsFailure() = %v, want %v -- %s", got, tc.want, tc.wantReason)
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
	if len(chain.guards) != 14 {
		t.Errorf("full chain has %d guards, want 14", len(chain.guards))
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
