// Code organization: test file split from turn_policy_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/llm"
	"kopos/internal/session"
)

func TestDeriveTurnEnvelopePolicy_SchedulingTurnUsesFocusedSchedulingEnvelope(t *testing.T) {
	policy := DeriveTurnEnvelopePolicyClassified("schedule a cron job that runs every 5 minutes and tell me exactly what was scheduled", TaskSynthesis{
		Intent:          "task",
		Complexity:      "simple",
		PlannedAction:   "execute_directly",
		RetrievalNeeded: false,
	}, PerceptionArtifact{}, 2, schedulingLeaningTurn)
	if policy.Weight != TurnWeightStandard {
		t.Fatalf("weight = %q, want %q", policy.Weight, TurnWeightStandard)
	}
	if policy.ToolProfile != ToolProfileFocusedScheduling {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedScheduling)
	}
	if policy.MaxTools != 4 {
		t.Fatalf("max tools = %d, want 4", policy.MaxTools)
	}
	if policy.AllowRetrieval {
		t.Fatal("focused scheduling turns should not enable retrieval by default")
	}
}

func TestDeriveTurnEnvelopePolicy_CronInventoryUsesFocusedSchedulingWithoutCreateClarification(t *testing.T) {
	prompt := "Please provide an inventory of the cron jobs that are or were scheduled for today"
	synthesis := SynthesizeTaskStateClassified(prompt, 2, nil, schedulingLeaningTurn)
	policy := DeriveTurnEnvelopePolicyClassified(prompt, synthesis, PerceptionArtifact{}, 2, schedulingLeaningTurn)
	if policy.ToolProfile != ToolProfileFocusedScheduling {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedScheduling)
	}
	if isUnderspecifiedCronCreate(prompt) {
		t.Fatal("cron inventory must not be treated as under-specified cron creation")
	}
}

func TestDeriveTurnEnvelopePolicy_SchedulingAliasFollowupStaysFocusedSchedulingEnvelope(t *testing.T) {
	prompt := "Create the quiet ticker now and tell me exactly what was scheduled."
	synthesis := SynthesizeTaskStateClassified(prompt, 5, nil, schedulingLeaningTurn)
	policy := DeriveTurnEnvelopePolicyClassified(prompt, synthesis, PerceptionArtifact{}, 5, schedulingLeaningTurn)
	if synthesis.Intent != "task" {
		t.Fatalf("intent = %q, want task", synthesis.Intent)
	}
	if policy.ToolProfile != ToolProfileFocusedScheduling {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedScheduling)
	}
}

func TestDeriveTurnEnvelopePolicy_FilesystemInspectionUsesFocusedInspectionEnvelope(t *testing.T) {
	// The embedder inspection head decides this turn (inspectionLeaningTurn);
	// no word list does. The soak proves the head on real prompts.
	policy := DeriveTurnEnvelopePolicyClassified("Count markdown files recursively in the target docs dir and return only the number.", TaskSynthesis{
		Intent:          "task",
		Complexity:      "simple",
		PlannedAction:   "execute_directly",
		RetrievalNeeded: false,
	}, PerceptionArtifact{}, 2, inspectionLeaningTurn)
	if policy.Weight != TurnWeightStandard {
		t.Fatalf("weight = %q, want %q", policy.Weight, TurnWeightStandard)
	}
	if policy.ToolProfile != ToolProfileFocusedInspection {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedInspection)
	}
	if policy.AllowRetrieval {
		t.Fatal("focused inspection turns should not enable retrieval by default")
	}
}

func TestDeriveTurnEnvelopePolicy_InspectionQuestionUsesFocusedInspectionEnvelope(t *testing.T) {
	// The embedder inspection head decides this turn (inspectionLeaningTurn);
	// no word list does. The soak proves the head on real prompts.
	prompt := "What's in your vault right now?"
	synthesis := SynthesizeTaskStateClassified(prompt, 1, nil, inspectionLeaningTurn)
	policy := DeriveTurnEnvelopePolicyClassified(prompt, synthesis, PerceptionArtifact{}, 1, inspectionLeaningTurn)

	if synthesis.Intent != "task" {
		t.Fatalf("intent = %q, want task", synthesis.Intent)
	}
	if policy.ToolProfile != ToolProfileFocusedInspection {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedInspection)
	}
	if policy.AllowRetrieval {
		t.Fatal("inspection-shaped questions should not enable retrieval by default")
	}
}

func TestDeriveTurnEnvelopePolicy_PathProjectListingUsesFocusedInspectionEnvelope(t *testing.T) {
	prompt := "What about a list of the projects in /Users/operator/code?"
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if synthesis.Intent != "task" {
		t.Fatalf("intent = %q, want task", synthesis.Intent)
	}
	if policy.ToolProfile != ToolProfileFocusedInspection {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedInspection)
	}
	if policy.AllowRetrieval {
		t.Fatal("path-shaped project listing should not enable retrieval by default")
	}
}

func TestDeriveTurnEnvelopePolicy_ComplexRepoArchitectureReviewUsesFocusedInspectionEnvelope(t *testing.T) {
	prompt := "Please review all of the subdirectories associated with the project at ~/code/kopos and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code. Then provide me with a summary of the alignment between architecture documentation and code implementation."
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if synthesis.Intent != "task" {
		t.Fatalf("intent = %q, want task", synthesis.Intent)
	}
	if synthesis.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", synthesis.PlannedAction)
	}
	if policy.Weight != TurnWeightStandard {
		t.Fatalf("weight = %q, want %q", policy.Weight, TurnWeightStandard)
	}
	if policy.ToolProfile != ToolProfileFocusedInspection {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedInspection)
	}
	if policy.AllowRetrieval {
		t.Fatal("repo architecture inspection should not enable retrieval by default")
	}
	if !policy.AllowRetryExpansion {
		t.Fatal("repo architecture inspection should allow retry expansion")
	}
}

func TestDeriveTurnEnvelopePolicy_SourceBackedCodeUsesFocusedSourceCodeEnvelope(t *testing.T) {
	prompt := "Refactor the configuration parser to support hot-reload with validation, rollback on failure, and emit structured change events."
	synthesis := SynthesizeTaskStateClassified(prompt, 1, nil, actionLeaningTurn)
	policy := DeriveTurnEnvelopePolicyClassified(prompt, synthesis, PerceptionArtifact{}, 1, actionLeaningTurn)

	if synthesis.Intent != "task" {
		t.Fatalf("intent = %q, want task", synthesis.Intent)
	}
	if policy.ToolProfile != ToolProfileFocusedSourceCode {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedSourceCode)
	}
	if policy.AllowRetrieval {
		t.Fatal("source-backed code envelope should keep retrieval neutral by default")
	}
	if policy.MaxTools != 8 {
		t.Fatalf("max tools = %d, want 8", policy.MaxTools)
	}
}

func TestDeriveTurnEnvelopePolicy_DerivableQuestionUsesMinimalEnvelope(t *testing.T) {
	prompt := "What is 2 + 2?"
	synthesis := SynthesizeTaskStateClassified(prompt, 1, nil, questionLeaningTurn)
	policy := DeriveTurnEnvelopePolicyClassified(prompt, synthesis, PerceptionArtifact{}, 1, questionLeaningTurn)

	if synthesis.Intent != "question" {
		t.Fatalf("intent = %q, want question", synthesis.Intent)
	}
	if !policy.LightweightToolSurface {
		t.Fatal("derivable direct-fact question should use lightweight tool surface")
	}
	if policy.AllowRetrieval {
		t.Fatal("derivable direct-fact question should not allow retrieval")
	}
	if policy.Weight != TurnWeightLight {
		t.Fatalf("weight = %q, want %q", policy.Weight, TurnWeightLight)
	}
}

func TestDeriveTurnEnvelopePolicy_TildeDistributionUsesFocusedInspectionEnvelope(t *testing.T) {
	prompt := "give me the file distribution in the folder ~"
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if synthesis.Intent != "task" {
		t.Fatalf("intent = %q, want task", synthesis.Intent)
	}
	if policy.ToolProfile != ToolProfileFocusedInspection {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedInspection)
	}
	if policy.AllowRetrieval {
		t.Fatal("tilde-distribution inspection should not enable retrieval by default")
	}
}

func TestDeriveTurnEnvelopePolicy_InspectionBackedReportAuthoringUsesFocusedAnalysisAuthoringEnvelope(t *testing.T) {
	prompt := "Generate a report on all development projects in my code directory, include project path, project name, project language(s), first edit date, last edit date, and whether the project is out of date with the remote origin repo, then write the report as a new document to my Obsidian vault on my Desktop."
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if synthesis.Intent != "task" {
		t.Fatalf("intent = %q, want task", synthesis.Intent)
	}
	if policy.ToolProfile != ToolProfileFocusedAnalysisAuthoring {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedAnalysisAuthoring)
	}
	if policy.AllowRetrieval {
		t.Fatal("inspection-backed report authoring should not enable retrieval by default")
	}
	if policy.MaxTools != 8 {
		t.Fatalf("max tools = %d, want 8", policy.MaxTools)
	}
}

func TestDeriveTurnEnvelopePolicy_SourceBackedRunbookArtifactDoesNotTriggerAuthorityMutation(t *testing.T) {
	prompt := "Read tmp/procedural-workflow-4/requirements.txt and then create tmp/procedural-workflow-4/deploy-config.json with content {\"service\":\"payments-api\",\"environment\":\"staging\",\"strategy\":\"rolling\"} and create tmp/procedural-workflow-4/rollout-runbook.md with content # Rollout Runbook\n\n1. Deploy payments-api to staging.\n2. Use a rolling strategy.\n3. Verify health checks before promotion.\n"
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if policy.AllowAuthorityMutation {
		t.Fatal("artifact file named runbook should not trigger authority mutation mode")
	}
	if policy.ToolProfile != ToolProfileFocusedAuthoring {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedAuthoring)
	}
}

func TestRequiresExplicitAuthorityMutation_ExplicitCanonicalMemoryPersistence(t *testing.T) {
	prompt := "Capture this deployment policy into canonical memory and store the rule in the policy store for future turns."
	if !requiresExplicitAuthorityMutation(prompt) {
		t.Fatal("explicit canonical-memory persistence should allow authority mutation")
	}
}

func TestTurnEnvelopePolicy_ExpandedPromotesLightweightTurn(t *testing.T) {
	expanded := (TurnEnvelopePolicy{
		Weight:                 TurnWeightLight,
		ContextBudget:          1536,
		AllowRetrieval:         false,
		LightweightToolSurface: true,
		AllowRetryExpansion:    true,
	}).Expanded()

	if expanded.Weight != TurnWeightStandard {
		t.Fatalf("expanded weight = %q, want %q", expanded.Weight, TurnWeightStandard)
	}
	if !expanded.AllowRetrieval {
		t.Fatal("expanded policy should allow retrieval")
	}
	if expanded.LightweightToolSurface {
		t.Fatal("expanded policy should restore normal tool pruning")
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyLightweightSuppressesTools(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	stats, err := (TurnEnvelopePolicy{
		Weight:                 TurnWeightLight,
		LightweightToolSurface: true,
	}).applyToolPolicy(context.Background(), sess, nil)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	if got := len(sess.SelectedToolDefs()); got != 0 {
		t.Fatalf("selected tools = %d, want 0", got)
	}
	if stats.EmbeddingStatus != "policy_lightweight" {
		t.Fatalf("embedding status = %q, want policy_lightweight", stats.EmbeddingStatus)
	}
}

func TestTurnEnvelopePolicy_ContextSettingSuppressesActionTools(t *testing.T) {
	prompt := "For the rest of this session, 'quiet ticker' means a cron job every 5 minutes with the plain task payload record tick. Briefly acknowledge this setup."
	policy := DeriveTurnEnvelopePolicy(prompt, SynthesizeTaskState(prompt, 2, nil), 2)
	if policy.Weight != TurnWeightLight {
		t.Fatalf("weight = %q, want %q", policy.Weight, TurnWeightLight)
	}
	if !policy.LightweightToolSurface {
		t.Fatal("context-setting policy should use lightweight tool surface")
	}
	if policy.AllowRetrieval {
		t.Fatal("context-setting policy should not widen into retrieval")
	}
	sess := session.New("sess-context", "agent-1", "Test")
	stats, err := policy.applyToolPolicy(context.Background(), sess, &countingPolicyPruner{
		pinned: []string{"cron", "list_directory"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "cron"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 2}, nil
		},
	})
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	if got := len(sess.SelectedToolDefs()); got != 0 {
		t.Fatalf("selected tools = %d, want 0", got)
	}
	if stats.EmbeddingStatus != "policy_lightweight" {
		t.Fatalf("embedding status = %q, want policy_lightweight", stats.EmbeddingStatus)
	}
}

func TestTurnEnvelopePolicy_LightweightDoesNotSuppressPinnedWebTool(t *testing.T) {
	sess := session.New("sess-web", "agent-1", "Test")
	sess.AddUserMessage("see if you can use the ghola tool to pull the main page of www.metacritic.com")
	pruner := &countingPolicyPruner{
		pinned: []string{"ghola"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "ghola"}}}, agenttools.ToolSearchStats{
				CandidatesSelected: 1,
				EmbeddingStatus:    "ok",
			}, nil
		},
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:                 TurnWeightLight,
		LightweightToolSurface: true,
		MaxTools:               1,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := sess.SelectedToolDefs()
	if len(got) != 1 || got[0].Function.Name != "ghola" {
		t.Fatalf("selected tools = %+v, want pinned ghola", got)
	}
	if stats.EmbeddingStatus == "policy_lightweight" {
		t.Fatal("pinned web tool must not be bypassed by lightweight suppression")
	}
}

func TestDeriveTurnEnvelopePolicy_PublicWebReadUsesFocusedWebProfile(t *testing.T) {
	synthesis := SynthesizeTaskState(
		"Can you use the Playwright MCP to surf the page?",
		1,
		[]string{"browser playwright mcp page browse surf navigate"},
	)
	got := DeriveTurnEnvelopePolicyClassified("Can you use the Playwright MCP to surf the page?", synthesis, BuildPerceptionClassified("Can you use the Playwright MCP to surf the page?", synthesis, liveWebLeaningTurn), 5, liveWebLeaningTurn)
	if got.ToolProfile != ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want %q", got.ToolProfile, ToolProfileFocusedWebRead)
	}
	if got.AllowRetrieval {
		t.Fatal("focused web-read probe should not retrieve stale memories before attempting web tools")
	}
}

func TestDeriveTurnEnvelopePolicy_FreshExternalInfoUsesFocusedWebProfile(t *testing.T) {
	tests := []string{
		"Hello Duncan, what can you tell me about the weather in Mayran, Switzerland?",
		"What is the latest news about Acme?",
		"What's the current stock price for NVIDIA?",
		"Find tonight's football score.",
		"What's the geopolitical situation?",
	}
	for _, prompt := range tests {
		t.Run(prompt, func(t *testing.T) {
			synthesis := SynthesizeTaskState(prompt, 1, []string{"web search current weather forecast news price score"})
			got := DeriveTurnEnvelopePolicyClassified(prompt, synthesis, BuildPerceptionClassified(prompt, synthesis, liveWebLeaningTurn), 1, liveWebLeaningTurn)
			if got.ToolProfile != ToolProfileFocusedWebRead {
				t.Fatalf("ToolProfile = %q, want %q", got.ToolProfile, ToolProfileFocusedWebRead)
			}
			if got.LightweightToolSurface {
				t.Fatal("fresh external info request must not suppress the web-read tool surface")
			}
			if got.AllowRetrieval {
				t.Fatal("fresh external info request should not retrieve stale memories before attempting web tools")
			}
		})
	}
}

func TestDeriveTurnEnvelopePolicy_MemoryBackedProactiveActionUsesFocusedMemoryProfile(t *testing.T) {
	prompt := "Review your memories and see if there is some proactive action you can take without requiring substantial input from me."
	synthesis := SynthesizeTaskState(prompt, 1, []string{"memory proactive action runtime"})
	got := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)
	if got.ToolProfile != ToolProfileFocusedMemoryAction {
		t.Fatalf("ToolProfile = %q, want %q", got.ToolProfile, ToolProfileFocusedMemoryAction)
	}
	if !got.AllowRetrieval {
		t.Fatal("memory-backed proactive action should allow retrieval")
	}
	if got.MaxTools != 8 {
		t.Fatalf("MaxTools = %d, want 8", got.MaxTools)
	}
}

func TestDeriveTurnEnvelopePolicy_MediaURLProjectionDoesNotForceWebRead(t *testing.T) {
	prompt := "review this\n[image url: https://example.com/diagram.png]"
	synthesis := SynthesizeTaskState(prompt, 1, []string{"web search current weather forecast news price score"})

	got := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)
	if got.ToolProfile == ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want media reference to stay out of public-web policy", got.ToolProfile)
	}
}

func TestEffectiveTurnPolicyContent_CorrectionInheritsFreshExternalObligation(t *testing.T) {
	sess := session.New("s1", "default", "Duncan")
	priorTurn := "Duncan, please check the current weather for Springfield, Switzerland and Geneva to Dubai flight disruptions today."
	sess.AddUserMessage(priorTurn)
	sess.AddAssistantMessage("I searched the wrong place.", nil)
	correction := "I think we have our wires crossed. I asked for Springfield, M-E-Y-R-I-N. There is no Tehran Switzerland."

	policyContent := resolvedPolicyContent(sess, correction, priorTurn)
	if policyContent == correction {
		t.Fatal("correction did not inherit prior live-info context")
	}
	synthesis := SynthesizeTaskState(correction, 2, []string{"web search current weather forecast news flight status"})
	got := DeriveTurnEnvelopePolicyClassified(policyContent, synthesis, BuildPerceptionClassified(policyContent, synthesis, liveWebLeaningTurn), 2, liveWebLeaningTurn)
	if got.ToolProfile != ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want %q", got.ToolProfile, ToolProfileFocusedWebRead)
	}
	if got.LightweightToolSurface {
		t.Fatal("live-info correction must not suppress web-read tools")
	}
}

func TestEffectiveTurnPolicyContent_SpelledPlaceCorrectionInheritsFreshExternalObligation(t *testing.T) {
	sess := session.New("s1", "default", "Duncan")
	priorTurn := "Duncan, tell me about the weather for the next week in Marin, Switzerland, and what impact if any it might have on flights from Geneva to Dubai."
	sess.AddUserMessage(priorTurn)
	sess.AddAssistantMessage("I checked the wrong place.", nil)
	correction := "The town name is Merin, M-E-Y-R-I-N, not M-A-Y-R-I-N."

	policyContent := resolvedPolicyContent(sess, correction, priorTurn)
	if policyContent == correction {
		t.Fatal("spelled place correction did not inherit prior live-info context")
	}
	if !strings.Contains(policyContent, "flights from Geneva to Dubai") {
		t.Fatalf("policy content did not retain prior live-info request: %q", policyContent)
	}
	synthesis := SynthesizeTaskState(correction, 2, []string{"web search current weather forecast flight status"})
	got := DeriveTurnEnvelopePolicyClassified(policyContent, synthesis, BuildPerceptionClassified(policyContent, synthesis, liveWebLeaningTurn), 2, liveWebLeaningTurn)
	if got.ToolProfile != ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want %q", got.ToolProfile, ToolProfileFocusedWebRead)
	}
}

func TestEffectiveTurnPolicyContent_GreetingDoesNotInheritFreshExternalObligation(t *testing.T) {
	sess := session.New("s1", "default", "Duncan")
	priorTurn := "What is the current weather in Springfield, Switzerland?"
	sess.AddUserMessage(priorTurn)
	sess.AddAssistantMessage("It looks stormy.", nil)
	greeting := "Hello Duncan, how are you?"

	// The gate rejects the greeting before the walk, so the prior turn is never
	// resolved even though the stub head would call it live-web.
	if got := resolvedPolicyContent(sess, greeting, priorTurn); got != greeting {
		t.Fatalf("greeting inherited prior live-info context: %q", got)
	}
}
