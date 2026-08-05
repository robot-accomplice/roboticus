package pipeline

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

func TestCodeAuditEvidenceOrderGuard_RetriesGitFirstAuditAdvice(t *testing.T) {
	g := &CodeAuditEvidenceOrderGuard{}
	ctx := &GuardContext{UserPrompt: "Which directory would you inspect first if this became a code audit?"}
	result := g.CheckWithContext("I would inspect the `.git/` directory first for version control history.", ctx)
	if result.Passed {
		t.Fatal("should reject code-audit advice that starts with repository metadata")
	}
	if !result.Retry {
		t.Fatal("should request retry instead of substituting canned prose")
	}
	if !strings.Contains(result.Reason, "source") {
		t.Fatalf("reason = %q, want source-evidence explanation", result.Reason)
	}
}

func TestCodeAuditEvidenceOrderGuard_RetriesHiddenToolingFirstAuditAdvice(t *testing.T) {
	g := &CodeAuditEvidenceOrderGuard{}
	ctx := &GuardContext{UserPrompt: "Which directory would you inspect first if this became a code audit?"}
	result := g.CheckWithContext("I would inspect the `.playwright-mcp/` directory first, as it likely contains implementation details.", ctx)
	if result.Passed {
		t.Fatal("should reject code-audit advice that starts with hidden/tooling state")
	}
	if !result.Retry {
		t.Fatal("should request retry instead of substituting canned prose")
	}
}

func TestCodeAuditEvidenceOrderGuard_AllowsImplementationFirstAuditAdvice(t *testing.T) {
	g := &CodeAuditEvidenceOrderGuard{}
	ctx := &GuardContext{UserPrompt: "Which directory would you inspect first if this became a code audit?"}
	result := g.CheckWithContext("I would inspect internal/ first, then cmd/, docs/, and tests before looking at `.git` history.", ctx)
	if !result.Passed {
		t.Fatalf("should pass implementation-first advice: %#v", result)
	}
}

func TestSubagentClaimGuard_NarratedDelegation(t *testing.T) {
	g := &SubagentClaimGuard{}
	ctx := &GuardContext{DelegationProvenance: DelegationProvenance{}}
	result := g.CheckWithContext("Let me delegate this to my specialist agent.", ctx)
	if result.Passed {
		t.Error("should reject narrated delegation without provenance")
	}
	if !result.Retry {
		t.Error("should request retry")
	}
}

func TestSubagentClaimGuard_CompletedProvenance(t *testing.T) {
	g := &SubagentClaimGuard{}
	ctx := &GuardContext{DelegationProvenance: DelegationProvenance{
		SubagentTaskStarted: true, SubagentTaskCompleted: true, SubagentResultAttached: true,
	}}
	result := g.CheckWithContext("Here are the results from the specialist.", ctx)
	if !result.Passed {
		t.Error("should pass with completed provenance")
	}
}

func TestTaskDeferralGuard_RetriesWhenWebSearchFailsButHTTPFetchRemainsUnused(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "What can you tell me about the current weather in Springfield, Switzerland and whether it could affect Geneva Airport?",
		SelectedToolNames: []string{"web_search", "http_fetch", "ghola"},
		ToolResults: []ToolResultEntry{
			{
				ToolName:   "web_search",
				Output:     "Error: search provider challenge returned instead of search results",
				CallFailed: true,
			},
		},
	}

	result := g.CheckWithContext("The web search tool failed because DuckDuckGo returned a CAPTCHA, so I cannot answer from memory.", ctx)
	if result.Passed || !result.Retry {
		t.Fatalf("result = %#v, want retry", result)
	}
	if result.Reason != "web-read turn finalized after failed web-read while alternate selected web-read tools remained unused" {
		t.Fatalf("reason = %q", result.Reason)
	}
}

func TestTaskDeferralGuard_AllowsConcreteBlockAfterAllSelectedWebReadsFail(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "What can you tell me about the current weather in Springfield, Switzerland and whether it could affect Geneva Airport?",
		SelectedToolNames: []string{"web_search", "http_fetch"},
		ToolResults: []ToolResultEntry{
			{
				ToolName: "web_search",
				Output:   "Error: search provider challenge returned instead of search results",
			},
			{
				ToolName: "http_fetch",
				Output:   "Error: fetch request failed: context deadline exceeded",
			},
		},
	}

	result := g.CheckWithContext("Both selected web-read paths failed: web_search hit a CAPTCHA and http_fetch timed out.", ctx)
	if !result.Passed {
		t.Fatalf("result = %#v, want concrete blocker pass after all selected web-read paths failed", result)
	}
}

func TestTaskDeferralGuard_DoesNotRetryImpossibleStructuredEvidenceWithoutToolSurface(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:             "Get the current Metacritic score for Vampire Crawlers",
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
	}

	result := g.CheckWithContext("I cannot verify the score because no web-read tool is selected for this turn.", ctx)
	if !result.Passed {
		t.Fatalf("result = %#v, want no retry when required evidence has no matching tool surface", result)
	}
}

func TestTaskDeferralGuard_RetriesStructuredEvidenceWithMatchingToolSurface(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:             "Get the current Metacritic score for Vampire Crawlers",
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		SelectedToolNames:      []string{"ghola"},
	}

	result := g.CheckWithContext("I will proceed with the score extraction.", ctx)
	if result.Passed || !result.Retry {
		t.Fatalf("result = %#v, want retry when web-read proof is enforceable", result)
	}
}
