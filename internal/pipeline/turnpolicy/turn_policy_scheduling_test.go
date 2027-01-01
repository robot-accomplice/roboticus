// Code organization: test file split from turn_policy_test.go by responsibility (~500-line cap).
package turnpolicy

import (
	"roboticus/internal/core"
	"testing"

	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
)

func TestDeriveTurnEnvelopePolicy_SchedulingTurnUsesFocusedSchedulingEnvelope(t *testing.T) {
	policy := DeriveTurnEnvelopePolicyClassified("schedule a cron job that runs every 5 minutes and tell me exactly what was scheduled", tasksynth.TaskSynthesis{
		Intent:          "task",
		Complexity:      "simple",
		PlannedAction:   "execute_directly",
		RetrievalNeeded: false,
	}, perception.PerceptionArtifact{}, 2, schedulingLeaningTurn, core.TurnEnvelopesConfig{})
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

func TestDeriveTurnEnvelopePolicy_SchedulingAliasFollowupStaysFocusedSchedulingEnvelope(t *testing.T) {
	prompt := "Create the quiet ticker now and tell me exactly what was scheduled."
	synthesis := tasksynth.SynthesizeTaskStateClassified(prompt, 5, nil, schedulingLeaningTurn)
	policy := DeriveTurnEnvelopePolicyClassified(prompt, synthesis, perception.PerceptionArtifact{}, 5, schedulingLeaningTurn, core.TurnEnvelopesConfig{})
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
	policy := DeriveTurnEnvelopePolicyClassified("Count markdown files recursively in the target docs dir and return only the number.", tasksynth.TaskSynthesis{
		Intent:          "task",
		Complexity:      "simple",
		PlannedAction:   "execute_directly",
		RetrievalNeeded: false,
	}, perception.PerceptionArtifact{}, 2, inspectionLeaningTurn, core.TurnEnvelopesConfig{})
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
	synthesis := tasksynth.SynthesizeTaskStateClassified(prompt, 1, nil, inspectionLeaningTurn)
	policy := DeriveTurnEnvelopePolicyClassified(prompt, synthesis, perception.PerceptionArtifact{}, 1, inspectionLeaningTurn, core.TurnEnvelopesConfig{})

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
	synthesis := tasksynth.SynthesizeTaskState(prompt, 1, nil)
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
	prompt := "Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code. Then provide me with a summary of the alignment between architecture documentation and code implementation."
	synthesis := tasksynth.SynthesizeTaskState(prompt, 1, nil)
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
	synthesis := tasksynth.SynthesizeTaskStateClassified(prompt, 1, nil, actionLeaningTurn)
	policy := DeriveTurnEnvelopePolicyClassified(prompt, synthesis, perception.PerceptionArtifact{}, 1, actionLeaningTurn, core.TurnEnvelopesConfig{})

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
	synthesis := tasksynth.SynthesizeTaskStateClassified(prompt, 1, nil, questionLeaningTurn)
	policy := DeriveTurnEnvelopePolicyClassified(prompt, synthesis, perception.PerceptionArtifact{}, 1, questionLeaningTurn, core.TurnEnvelopesConfig{})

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
	synthesis := tasksynth.SynthesizeTaskState(prompt, 1, nil)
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
	cl := classify.TurnClassification{
		Classified:          true,
		ArtifactWriteMargin: classify.TurnArtifactWriteThreshold + 0.01,
		InspectionMargin:    classify.TurnInspectionThreshold + 0.01,
	}
	synthesis := tasksynth.SynthesizeTaskStateClassified(prompt, 1, nil, cl)
	policy := DeriveTurnEnvelopePolicyClassified(prompt, synthesis, perception.BuildPerception(prompt, synthesis), 1, cl, core.TurnEnvelopesConfig{})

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
	synthesis := tasksynth.SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if policy.ToolProfile != ToolProfileFocusedAuthoring {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedAuthoring)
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

func TestDeriveTurnEnvelopePolicy_PublicWebReadUsesFocusedWebProfile(t *testing.T) {
	synthesis := tasksynth.SynthesizeTaskState(
		"Can you use the Playwright MCP to surf the page?",
		1,
		[]string{"browser playwright mcp page browse surf navigate"},
	)
	got := DeriveTurnEnvelopePolicyClassified("Can you use the Playwright MCP to surf the page?", synthesis, perception.BuildPerceptionClassified("Can you use the Playwright MCP to surf the page?", synthesis, liveWebLeaningTurn), 5, liveWebLeaningTurn, core.TurnEnvelopesConfig{})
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
			synthesis := tasksynth.SynthesizeTaskState(prompt, 1, []string{"web search current weather forecast news price score"})
			got := DeriveTurnEnvelopePolicyClassified(prompt, synthesis, perception.BuildPerceptionClassified(prompt, synthesis, liveWebLeaningTurn), 1, liveWebLeaningTurn, core.TurnEnvelopesConfig{})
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
	synthesis := tasksynth.SynthesizeTaskState(prompt, 1, []string{"memory proactive action runtime"})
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
	synthesis := tasksynth.SynthesizeTaskState(prompt, 1, []string{"web search current weather forecast news price score"})

	got := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)
	if got.ToolProfile == ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want media reference to stay out of public-web policy", got.ToolProfile)
	}
}
