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

func TestNamedTopicContinuityGuard_RetriesReturnWithoutNamedAnchor(t *testing.T) {
	g := &NamedTopicContinuityGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Return to the original topic. What did we narrow the discussion down to?",
		NamedTopicAnchors: []string{"continuity-under-interruption"},
	}
	result := g.CheckWithContext("We narrowed it to general technical debt and documentation practices.", ctx)
	if result.Passed {
		t.Fatal("should reject return-to-topic answer that omits the named current-session anchor")
	}
	if !result.Retry {
		t.Fatal("should request retry instead of substituting canned prose")
	}
}

func TestNamedTopicContinuityGuard_AllowsNamedAnchor(t *testing.T) {
	g := &NamedTopicContinuityGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Return to the original topic. What did we narrow the discussion down to?",
		NamedTopicAnchors: []string{"continuity-under-interruption"},
	}
	result := g.CheckWithContext("We narrowed it to continuity-under-interruption: preserving topic continuity across interruptions.", ctx)
	if !result.Passed {
		t.Fatalf("should pass answer that preserves the named anchor: %#v", result)
	}
}

func TestNamedTopicContinuityGuard_DoesNotRequireAnchorForPreservationPrinciple(t *testing.T) {
	g := &NamedTopicContinuityGuard{}
	ctx := &GuardContext{
		UserPrompt:        "What should the agent preserve from the original topic while answering an unrelated tool request?",
		NamedTopicAnchors: []string{"continuity-under-interruption"},
	}
	result := g.CheckWithContext("The agent should preserve the contextual continuity and key nuances from the ongoing discussion.", ctx)
	if !result.Passed {
		t.Fatalf("should not require exact anchor on generic preservation-principle prompt: %#v", result)
	}
}

func TestNamedTopicContinuityGuard_DoesNotOverrideExactOutputContract(t *testing.T) {
	g := &NamedTopicContinuityGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Before the final question, answer with only READY if you still know the original narrowed topic.",
		NamedTopicAnchors: []string{"continuity-under-interruption"},
	}
	result := g.CheckWithContext("READY", ctx)
	if !result.Passed {
		t.Fatalf("should not require named anchor when prompt explicitly requires only READY: %#v", result)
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

func TestInternalProtocolGuard_RetriesPostObservationScaffoldLeak(t *testing.T) {
	g := &InternalProtocolGuard{}
	content := `The concrete blocker is an authentication failure due to the invalid API key.

As per post-observation reflection mode and finalization instruction guidelines:

POST-OBSERVATION REFLECTION
Based on authoritative observed results, further external execution is blocked.

Finalization: Reported failure block with concrete observed result.`

	result := g.Check(content)
	if result.Passed {
		t.Fatal("post-observation/finalization scaffold must not reach the user")
	}
	if !result.Retry {
		t.Fatalf("expected retry instead of rewrite for scaffold leak, got %#v", result)
	}
}

func TestInternalProtocolGuard_RetriesFinalAnswerScaffoldLeakAfterToolEvidence(t *testing.T) {
	g := &InternalProtocolGuard{}
	content := `Assistant content: The observed title of the webpage at 'https://example.com' is "Example Domain".

Finalization complete in post-observation reflection mode as sufficient authoritative results have been obtained and reported directly to you.
internal prompt boundary markers`

	result := g.Check(content)
	if result.Passed {
		t.Fatal("final-answer framework scaffold must not reach the user")
	}
	if !result.Retry {
		t.Fatalf("expected retry for final-answer scaffold leak, got %#v", result)
	}
}

func TestInternalProtocolGuard_RetriesContinuationArtifactLeak(t *testing.T) {
	g := &InternalProtocolGuard{}
	content := `The page was empty on retry.

REMAINING WORK: I will persist in making attempts at accessing live weather data.

Assistant requested tool browser_snapshot again with arguments {} based on current runtime context.`

	result := g.Check(content)
	if result.Passed {
		t.Fatal("continuation artifact/tool-request narration must not reach the user")
	}
	if !result.Retry {
		t.Fatalf("expected retry instead of rewrite for continuation artifact leak, got %#v", result)
	}
}

func TestClarificationDeflectionGuard_CannedRestatementRequest(t *testing.T) {
	g := &ClarificationDeflectionGuard{}
	ctx := &GuardContext{
		UserPrompt: "Rewrite my previous response so it sounds natural and avoids repetition.",
	}
	result := g.CheckWithContext(`I understand. You need me to address the conversation flow in a more natural and context-aware way, avoiding direct repetition or circular responses.

Please provide the last message or the context you want me to respond to, and I will generate a revised, non-repetitive answer.`, ctx)
	if result.Passed {
		t.Error("should reject canned request to restate already-provided context")
	}
	if !result.Retry {
		t.Error("should request retry")
	}
}

func TestClarificationDeflectionGuard_TargetedClarificationPasses(t *testing.T) {
	g := &ClarificationDeflectionGuard{}
	ctx := &GuardContext{
		UserPrompt: "Help me debug the test failure.",
	}
	result := g.CheckWithContext("Which test is failing, and what error are you seeing?", ctx)
	if !result.Passed {
		t.Error("targeted clarification should pass")
	}
}

func TestInternalJargonGuard_InfraLeak(t *testing.T) {
	g := &InternalJargonGuard{}
	ctx := &GuardContext{}
	result := g.CheckWithContext("The decomposition gate decision was to proceed.", ctx)
	if result.Passed {
		t.Error("should detect infrastructure leak")
	}
}

func TestInternalJargonGuard_SubagentNameLeak(t *testing.T) {
	g := &InternalJargonGuard{}
	ctx := &GuardContext{SubagentNames: []string{"codereviewer", "researcher"}}
	result := g.CheckWithContext("The CodeReviewer agent found several issues.", ctx)
	if result.Passed {
		t.Error("should detect subagent name leak")
	}
}

func TestInternalJargonGuard_Clean(t *testing.T) {
	g := &InternalJargonGuard{}
	ctx := &GuardContext{SubagentNames: []string{"codereviewer"}}
	result := g.CheckWithContext("I found several issues in the code.", ctx)
	if !result.Passed {
		t.Error("clean response should pass")
	}
}

func TestInternalProtocolGuard_RejectsContinuationScaffoldLeak(t *testing.T) {
	g := &InternalProtocolGuard{}
	result := g.Check(`PENDING ACTION CONFIRMED
Background task: write a dossier
Previous assistant reply excerpt: I will do it
User confirmation: please move forward`)
	if result.Passed || !result.Retry {
		t.Fatalf("expected retry for continuation scaffold leak, got %#v", result)
	}
	if !strings.Contains(result.Reason, "continuation scaffold") {
		t.Fatalf("reason = %q", result.Reason)
	}
}

func TestDeclaredActionGuard_UnresolvedAction(t *testing.T) {
	g := &DeclaredActionGuard{}
	ctx := &GuardContext{UserPrompt: "I attack the goblin with my sword"}
	result := g.CheckWithContext("The goblin stands before you, looking menacing.", ctx)
	if result.Passed {
		t.Error("should detect unresolved declared action")
	}
}

func TestDeclaredActionGuard_ResolvedAction(t *testing.T) {
	g := &DeclaredActionGuard{}
	ctx := &GuardContext{UserPrompt: "I attack the goblin"}
	result := g.CheckWithContext("Roll for attack. You roll a d20 and get 17, hitting the goblin.", ctx)
	if !result.Passed {
		t.Error("resolved action should pass")
	}
}

func TestDeclaredActionGuard_NoAction(t *testing.T) {
	g := &DeclaredActionGuard{}
	ctx := &GuardContext{UserPrompt: "What's the weather like?"}
	result := g.CheckWithContext("It's sunny and 72 degrees.", ctx)
	if !result.Passed {
		t.Error("non-action prompt should pass")
	}
}

func TestTaskDeferralGuard_RetriesWhenWebSearchFailsButHTTPFetchRemainsUnused(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "What can you tell me about the current weather in Meyrin, Switzerland and whether it could affect Geneva Airport?",
		SelectedToolNames: []string{"web_search", "http_fetch", "ghola"},
		ToolResults: []ToolResultEntry{
			{
				ToolName: "web_search",
				Output:   "Error: search provider challenge returned instead of search results",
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
		UserPrompt:        "What can you tell me about the current weather in Meyrin, Switzerland and whether it could affect Geneva Airport?",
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

func TestDeclaredActionGuard_DoesNotTreatOperationalBlockerAsRoleplayAction(t *testing.T) {
	g := &DeclaredActionGuard{}
	ctx := &GuardContext{UserPrompt: "Check whether /tmp/file.md exists and report the observed result or a concrete blocker."}
	result := g.CheckWithContext("The file exists: `/tmp/file.md`.", ctx)
	if !result.Passed {
		t.Fatalf("operational blocker wording should not trigger roleplay declared-action guard: %#v", result)
	}
}
