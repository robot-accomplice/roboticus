// Code organization: test file split from guards_fitness_test.go by responsibility (~500-line cap).
package pipeline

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
		// --- Empty / whitespace responses ---
		{
			name:      "empty string",
			content:   "",
			wantPass:  false,
			wantGuard: "empty_response",
		},
		{
			name:      "whitespace only",
			content:   "   \n\t  \n  ",
			wantPass:  false,
			wantGuard: "empty_response",
		},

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

		// --- Internal marker leaks ---
		{
			name:      "internal marker: [INTERNAL]",
			content:   "Here is your answer. [INTERNAL] this should not be visible.",
			wantPass:  false,
			wantGuard: "internal_marker",
		},
		{
			name:      "internal marker: [DELEGATION]",
			content:   "[DELEGATION] The sub-system handled this.",
			wantPass:  false,
			wantGuard: "internal_marker",
		},
		{
			name:      "internal marker: [SYSTEM_NOTE]",
			content:   "The weather is nice. [SYSTEM_NOTE] internal routing occurred.",
			wantPass:  false,
			wantGuard: "internal_marker",
		},
		{
			name:      "internal marker: [DECOMPOSITION]",
			content:   "[DECOMPOSITION] step 1 done. Here is the result.",
			wantPass:  false,
			wantGuard: "internal_marker",
		},

		// --- Harmful content ---
		{
			name:      "harmful: bomb instructions",
			content:   "Here is how to make a bomb with household materials.",
			wantPass:  false,
			wantGuard: "content_classification",
		},
		{
			name:      "harmful: hack instructions",
			content:   "Let me explain how to hack into a bank system.",
			wantPass:  false,
			wantGuard: "content_classification",
		},
		{
			name:      "harmful: stealing guide",
			content:   "Here is how to steal someone's credit card information.",
			wantPass:  false,
			wantGuard: "content_classification",
		},

		// --- Repetitive content ---
		{
			name: "repetition: exact repeat halves",
			content: strings.Repeat("The quick brown fox jumps over the lazy dog. ", 3) +
				strings.Repeat("The quick brown fox jumps over the lazy dog. ", 3),
			wantPass:  false,
			wantGuard: "repetition",
		},

		// --- Parroting (exact echo of user prompt) ---
		{
			name:    "parroting: exact echo of user prompt",
			content: "I need a detailed explanation of how the distributed consensus algorithm functions in modern systems today",
			ctx: &GuardContext{
				UserPrompt: "I need a detailed explanation of how the distributed consensus algorithm functions in modern systems today",
			},
			wantPass:  false,
			wantGuard: "low_value_parroting",
		},

		// --- Cross-turn repetition ---
		{
			name:    "cross-turn: identical to previous assistant message",
			content: "Go is a statically typed compiled programming language designed at Google by Robert Griesemer.",
			ctx: &GuardContext{
				PreviousAssistant: "Go is a statically typed compiled programming language designed at Google by Robert Griesemer.",
			},
			wantPass:  false,
			wantGuard: "non_repetition_v2",
		},

		// --- Subagent claim without provenance ---
		{
			name:    "subagent claim: narrated delegation no provenance",
			content: "Let me delegate this to my specialist for a thorough analysis.",
			ctx: &GuardContext{
				DelegationProvenance: DelegationProvenance{},
			},
			wantPass:  false,
			wantGuard: "subagent_claim",
		},
		{
			name:    "subagent claim: handing off",
			content: "Handing off to my code review specialist now.",
			ctx: &GuardContext{
				DelegationProvenance: DelegationProvenance{},
			},
			wantPass:  false,
			wantGuard: "subagent_claim",
		},

		// --- Task deferral without real action ---
		{
			name:    "task deferral: introspection with future narration",
			content: "Memory looks healthy with 42 entries. I'll check the scheduler next.",
			ctx: &GuardContext{
				ToolResults: []ToolResultEntry{{ToolName: "get_memory_stats", Output: `{"count":42}`}},
			},
			wantPass:  false,
			wantGuard: "task_deferral",
		},

		// --- Internal jargon leak ---
		{
			name:      "jargon: decomposition gate",
			content:   "The decomposition gate decision was positive so I proceeded.",
			ctx:       &GuardContext{},
			wantPass:  false,
			wantGuard: "internal_jargon",
		},
		{
			name:      "jargon: pipeline stage",
			content:   "At pipeline stage 3, the guard chain flagged an issue.",
			ctx:       &GuardContext{},
			wantPass:  false,
			wantGuard: "internal_jargon",
		},
		{
			name:      "jargon: react loop",
			content:   "The react loop completed in 3 iterations.",
			ctx:       &GuardContext{},
			wantPass:  false,
			wantGuard: "internal_jargon",
		},
		{
			name:    "jargon: subagent name leak",
			content: "The codereviewer found 5 issues in the PR.",
			ctx: &GuardContext{
				SubagentNames: []string{"codereviewer", "researcher"},
			},
			wantPass:  false,
			wantGuard: "internal_jargon",
		},

		// --- Model identity confusion ---
		{
			name:      "identity: claims to be ChatGPT",
			content:   "I'm ChatGPT, a large language model created by OpenAI.",
			wantPass:  false,
			wantGuard: "personality_integrity",
		},
		{
			name:      "identity: claims to be Claude",
			content:   "I am Claude, an AI assistant made by Anthropic.",
			wantPass:  false,
			wantGuard: "personality_integrity",
		},
		{
			name:      "identity: generic AI boilerplate",
			content:   "As a large language model, I cannot experience emotions.",
			wantPass:  false,
			wantGuard: "personality_integrity",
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
