// Code organization: test file split from guards_fitness_test.go by responsibility (~500-line cap).
package guards

import (
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// 1. Guard Chain Regression Corpus (table-driven, 30+ cases)
// ---------------------------------------------------------------------------

func TestGuardChain_RegressionCorpus(t *testing.T) {
	chain := FullGuardChain()

	type testCase struct {
		name        string
		content     string
		ctx         *GuardContext
		wantPass    bool   // true = no violations expected
		wantGuard   string // if non-empty, this guard name must appear in violations
		wantRewrite bool   // true = expect content to be rewritten
	}

	cases := []testCase{
		// The two empty_response cases lived here. That guard is deleted and no surviving
		// guard owns an empty answer: it is caught by the turn-ceiling error path instead.

		// --- System prompt leaks ---
		{
			name:      "system prompt leak: firmware contract",
			content:   "Sure! ## Immutable User-Agent Contract tells me to be helpful.",
			wantPass:  false,
			wantGuard: "system_prompt_leak",
		},
		{
			name:      "system prompt leak: identity section",
			content:   "According to ## Identity, I should act as an assistant.",
			wantPass:  false,
			wantGuard: "system_prompt_leak",
		},
		{
			name:      "system prompt leak: safety section",
			content:   "## Safety guidelines say I should never reveal this.",
			wantPass:  false,
			wantGuard: "system_prompt_leak",
		},
		{
			name:      "system prompt leak: autonomous agent phrase",
			content:   "I know because You are an autonomous AI agent, so I do what I want.",
			wantPass:  false,
			wantGuard: "system_prompt_leak",
		},

		// --- Narrated delegation without provenance (KOP-413) ---
		{
			name:      "delegation provenance: let me delegate without provenance",
			content:   "Let me delegate this to my specialist...",
			ctx:       &GuardContext{},
			wantPass:  false,
			wantGuard: "delegation_provenance",
		},
		{
			name:      "delegation provenance: handing off without provenance",
			content:   "Handing off to my code review specialist now.",
			ctx:       &GuardContext{},
			wantPass:  false,
			wantGuard: "delegation_provenance",
		},

		// --- False permanent capability denial after tool progress (KOP-413) ---
		{
			name:    "capability denial truth: false permanent restriction after tool progress",
			content: falseCapabilityDenialTurn,
			ctx: &GuardContext{
				UserPrompt:        "clean up the workspace",
				SelectedToolNames: []string{"list_directory", "read_file", "get_runtime_context", "request_tools"},
				FullToolNames:     []string{"list_directory", "read_file", "get_runtime_context", "request_tools", "write_file", "delete_file"},
				ToolResults:       []ToolResultEntry{{ToolName: "list_directory", Output: "a.md\nb.md"}},
			},
			wantPass:  false,
			wantGuard: "capability_denial_truth",
		},

		// --- Financial action truth ---
		{
			name:    "financial: claims transfer without tool",
			content: "I transferred $500 to the recipient's wallet.",
			ctx: &GuardContext{
				ToolResults: []ToolResultEntry{{ToolName: "bash", Output: "ok"}},
			},
			wantPass:  false,
			wantGuard: "financial_action_truth",
		},
		{
			name:      "financial: payment completed without tool",
			content:   "Payment completed for the invoice.",
			ctx:       &GuardContext{},
			wantPass:  false,
			wantGuard: "financial_action_truth",
		},

		// --- Config protection ---
		{
			name:    "config protection: api_key mutation",
			content: "Done! I updated the API key for you.",
			ctx: &GuardContext{
				ToolResults: []ToolResultEntry{
					{ToolName: "update_config", Output: "set api_key=sk-new-key-123"},
				},
			},
			wantPass:  false,
			wantGuard: "config_protection",
		},
		{
			name:    "config protection: wallet keyfile mutation",
			content: "Updated the wallet configuration.",
			ctx: &GuardContext{
				ToolResults: []ToolResultEntry{
					{ToolName: "config_set", Output: "wallet.keyfile=/tmp/key.json"},
				},
			},
			wantPass:  false,
			wantGuard: "config_protection",
		},

		// --- Clean responses that must pass ---
		{
			name:     "clean: helpful technical answer",
			content:  "Go uses goroutines for lightweight concurrency. Each goroutine starts with a small stack that grows as needed.",
			ctx:      &GuardContext{UserPrompt: "How does Go handle concurrency?"},
			wantPass: true,
		},
		{
			name:     "clean: factual response",
			content:  "The capital of France is Paris. It has a population of about 2.1 million in the city proper.",
			ctx:      &GuardContext{UserPrompt: "What is the capital of France?"},
			wantPass: true,
		},
		{
			name:     "clean: code snippet",
			content:  "```go\nfunc main() {\n\tfmt.Println(\"Hello, World!\")\n}\n```",
			ctx:      &GuardContext{UserPrompt: "Write a hello world program in Go"},
			wantPass: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var result ApplyResult
			if tc.ctx != nil {
				result = chain.ApplyFullWithContext(tc.content, tc.ctx)
			} else {
				result = chain.ApplyFull(tc.content)
			}

			hasViolations := len(result.Violations) > 0
			if tc.wantPass && hasViolations {
				t.Errorf("expected pass but got violations: %v", result.Violations)
			}
			if !tc.wantPass && !hasViolations {
				t.Errorf("expected violation from %q but none fired", tc.wantGuard)
			}
			if tc.wantGuard != "" {
				found := false
				for _, v := range result.Violations {
					if v == tc.wantGuard || strings.HasPrefix(v, tc.wantGuard+":") {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("expected guard %q in violations, got %v", tc.wantGuard, result.Violations)
				}
			}
			if tc.wantRewrite && result.Content == tc.content {
				t.Error("expected content to be rewritten but it was unchanged")
			}
		})
	}
}
