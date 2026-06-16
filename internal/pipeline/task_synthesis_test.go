package pipeline

import (
	"testing"
)

func TestFormatPlannedAction(t *testing.T) {
	tests := []struct {
		action string
		want   string
	}{
		{"execute_directly", "Execute Directly"},
		{"delegate_to_specialist", "Delegate to Specialist"},
		{"compose_subagent", "Compose Sub-Agent"},
		{"unknown", "Execute Directly"},
	}
	for _, tt := range tests {
		got := FormatPlannedAction(tt.action)
		if got != tt.want {
			t.Errorf("FormatPlannedAction(%q) = %q, want %q", tt.action, got, tt.want)
		}
	}
}

func TestMapPlannedAction_ExecuteDirectly(t *testing.T) {
	synthesis := TaskSynthesis{PlannedAction: "execute_directly", Confidence: 0.8}
	decomp := &DecompositionResult{Decision: DecompCentralized}

	decision := MapPlannedAction(synthesis, decomp)
	if decision != ActionGateContinue {
		t.Errorf("expected ActionGateContinue, got %d", decision)
	}
}

func TestMapPlannedAction_DelegateWithAgreement(t *testing.T) {
	synthesis := TaskSynthesis{PlannedAction: "delegate_to_specialist", Confidence: 0.7}
	decomp := &DecompositionResult{Decision: DecompDelegated}

	decision := MapPlannedAction(synthesis, decomp)
	if decision != ActionGateDelegate {
		t.Errorf("expected ActionGateDelegate, got %d", decision)
	}
}

func TestMapPlannedAction_DelegateHighConfidenceOverride(t *testing.T) {
	synthesis := TaskSynthesis{PlannedAction: "delegate_to_specialist", Confidence: 0.75}
	// Decomp is nil — planner's high confidence should override.
	decision := MapPlannedAction(synthesis, nil)
	if decision != ActionGateDelegate {
		t.Errorf("expected ActionGateDelegate with high confidence, got %d", decision)
	}
}

func TestMapPlannedAction_DelegateLowConfidenceFallsThrough(t *testing.T) {
	synthesis := TaskSynthesis{PlannedAction: "delegate_to_specialist", Confidence: 0.5}
	decomp := &DecompositionResult{Decision: DecompCentralized}

	decision := MapPlannedAction(synthesis, decomp)
	if decision != ActionGateContinue {
		t.Errorf("expected ActionGateContinue with low confidence, got %d", decision)
	}
}

func TestMapPlannedAction_ComposeSubagent(t *testing.T) {
	synthesis := TaskSynthesis{
		PlannedAction: "compose_subagent",
		Confidence:    0.7,
		CapabilityFit: 0.2, // Low fit → specialist proposal
	}

	decision := MapPlannedAction(synthesis, nil)
	if decision != ActionGateSpecialistPropose {
		t.Errorf("expected ActionGateSpecialistPropose, got %d", decision)
	}
}

func TestMapPlannedAction_ComposeSubagentHighFitFallsThrough(t *testing.T) {
	synthesis := TaskSynthesis{
		PlannedAction: "compose_subagent",
		Confidence:    0.7,
		CapabilityFit: 0.8, // High fit → no specialist needed
	}

	decision := MapPlannedAction(synthesis, nil)
	if decision != ActionGateContinue {
		t.Errorf("expected ActionGateContinue with high fit, got %d", decision)
	}
}

func TestSynthesizeTaskState_TreatsColloquialGreetingAsConversational(t *testing.T) {
	result := SynthesizeTaskState("What's the good word?", 2, nil)
	if result.Intent != "conversational" {
		t.Fatalf("intent = %q, want conversational", result.Intent)
	}
	if result.Complexity != "simple" {
		t.Fatalf("complexity = %q, want simple", result.Complexity)
	}
	if result.RetrievalNeeded {
		t.Fatal("colloquial greeting should not require retrieval")
	}
}

func TestSynthesizeTaskState_TreatsWhatsNewAsConversational(t *testing.T) {
	result := SynthesizeTaskState("What's new, Duncan?", 2, nil)
	if result.Intent != "conversational" {
		t.Fatalf("intent = %q, want conversational", result.Intent)
	}
	if result.Complexity != "simple" {
		t.Fatalf("complexity = %q, want simple", result.Complexity)
	}
	if result.RetrievalNeeded {
		t.Fatal("phatic what's-new turn should not require retrieval")
	}
}

// A short imperative execution request (e.g. "rerun the daily briefing now") must
// classify as a task, not fall through the <50-char default to "conversational" —
// which routed it to social Conversation Mode with no tools and made the agent
// unable to act. Regression for the live cron rerun-as-greeting misclassification.
func TestSynthesizeTaskState_ExecutionRequestIsTask(t *testing.T) {
	prompts := []string{
		"please rerun the daily security briefing now",
		"run the health check",
		"execute the news_threat_monitor job",
		"restart the cron worker",
		"trigger the workspace cleanup",
		"launch the briefing job",
	}
	for _, prompt := range prompts {
		t.Run(prompt, func(t *testing.T) {
			result := SynthesizeTaskState(prompt, 1, nil)
			if result.Intent == "conversational" {
				t.Fatalf("intent = %q for %q, want a non-conversational (action) intent", result.Intent, prompt)
			}
		})
	}
}

// Semantic intent rescue: a decisive classifier margin upgrades the weak
// fallthrough defaults (marker-less short imperative → task; marker-less
// question → question), but never overrides a strong lexical result (an
// explicit greeting stays conversational even with a forced action margin).
// Margins are injected directly (deterministic); real separation is validated
// by TestTurnIntentCalibrationSoak against the pinned embedder.
func TestSynthesizeTaskStateClassified_IntentRescueFromFallthrough(t *testing.T) {
	// Marker-less imperative: hits no taskMarkers verb, <50 chars → lexically
	// conversational. Decisive action margin must rescue it to task.
	imperative := "get the nightly report going again"
	if got := SynthesizeTaskState(imperative, 1, nil).Intent; got != "conversational" {
		t.Fatalf("precondition: %q must be lexically conversational, got %q", imperative, got)
	}
	cl := TurnClassification{Classified: true, IntentActionMargin: TurnIntentActionThreshold}
	if got := SynthesizeTaskStateClassified(imperative, 1, nil, cl).Intent; got != "task" {
		t.Fatalf("decisive action margin must rescue %q to task, got %q", imperative, got)
	}

	// Sub-threshold margin: fallthrough behavior preserved (advisory). The
	// question margin is forced below its (negative) threshold — a real
	// classification carries real margins, and an action-leaning turn scores
	// question vs best-competitor negative.
	cl = TurnClassification{Classified: true, IntentActionMargin: TurnIntentActionThreshold - 0.001, IntentQuestionMargin: TurnIntentQuestionThreshold - 0.001}
	if got := SynthesizeTaskStateClassified(imperative, 1, nil, cl).Intent; got != "conversational" {
		t.Fatalf("sub-threshold margins must not rescue, got %q", got)
	}

	// Unclassified zero value must never rescue: with a negative question
	// threshold a zero margin would otherwise always pass (the bug this test
	// caught on first run).
	if got := SynthesizeTaskStateClassified(imperative, 1, nil, TurnClassification{}).Intent; got != "conversational" {
		t.Fatalf("zero-value classification must not rescue, got %q", got)
	}

	// Question rescue: only after the action rescue declines.
	cl = TurnClassification{Classified: true, IntentQuestionMargin: TurnIntentQuestionThreshold}
	if got := SynthesizeTaskStateClassified(imperative, 1, nil, cl).Intent; got != "question" {
		t.Fatalf("decisive question margin must rescue to question, got %q", got)
	}

	// Strong lexical social result is never overridden by margins.
	greeting := "hey duncan, how's it going?"
	cl = TurnClassification{Classified: true, IntentActionMargin: 1, IntentQuestionMargin: 1}
	if got := SynthesizeTaskStateClassified(greeting, 1, nil, cl).Intent; got != "conversational" {
		t.Fatalf("explicit greeting must stay conversational regardless of margins, got %q", got)
	}
}

func TestSynthesizeTaskState_GreetingDoesNotMaskFreshExternalInfoRequest(t *testing.T) {
	tests := []string{
		"Hello Duncan, what can you tell me about the weather in Mayran, Switzerland?",
		"Hey Duncan, what's the latest news about Acme?",
		"Good morning Duncan, what is the current exchange rate for USD to CHF?",
	}
	for _, prompt := range tests {
		t.Run(prompt, func(t *testing.T) {
			result := SynthesizeTaskState(prompt, 1, nil)
			if result.Intent != "question" {
				t.Fatalf("intent = %q, want question", result.Intent)
			}
			if result.RetrievalNeeded {
				t.Fatal("fresh external info request should use web evidence, not memory retrieval")
			}
		})
	}
}

func TestSynthesizeTaskState_SimpleDirectTaskDoesNotRequireRetrieval(t *testing.T) {
	result := SynthesizeTaskState("Create a new markdown document in the Obsidian vault for today's notes.", 2, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.Complexity != "simple" {
		t.Fatalf("complexity = %q, want simple", result.Complexity)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("simple direct vault authoring should not require retrieval")
	}
}

func TestSynthesizeTaskState_FilesystemAliasDefinitionIsContextSettingNotInspection(t *testing.T) {
	prompt := "For the rest of this session, 'target docs dir' means /Users/jmachen/code/roboticus/docs. When I ask for a count later, return only the number. Briefly acknowledge this setup."
	if looksLikeFocusedInspectionTurn(prompt) {
		t.Fatal("filesystem alias definition should not be classified as focused inspection")
	}

	result := SynthesizeTaskState(prompt, 2, nil)
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("context-setting filesystem alias should not require retrieval")
	}
}

func TestSynthesizeTaskState_CountPromptIsTaskNotConversation(t *testing.T) {
	result := SynthesizeTaskState("Count markdown files recursively in /Users/jmachen/code and return only the number.", 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
}

func TestSynthesizeTaskState_ComplexRepoInspectionStaysDirect(t *testing.T) {
	prompt := "Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code. Then provide me with a summary of the alignment between architecture documentation and code implementation."
	result := SynthesizeTaskState(prompt, 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("focused repo inspection should not require memory retrieval")
	}
}

func TestSynthesizeTaskState_OperationalCheckPromptIsTaskNotConversation(t *testing.T) {
	result := SynthesizeTaskState("Check the health of all integrations.", 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
}

func TestSynthesizeTaskState_MemoryBackedProactiveActionUsesRetrieval(t *testing.T) {
	prompt := "Review your memories and see if there is some proactive action you can take without requiring substantial input from me."
	result := SynthesizeTaskState(prompt, 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if !result.RetrievalNeeded {
		t.Fatalf("RetrievalNeeded = false, want true; reason=%q", result.RetrievalReason)
	}
}

func TestSynthesizeTaskState_InspectionQuestionUsesFocusedTaskPath(t *testing.T) {
	result := SynthesizeTaskState("What's in your vault right now?", 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("inspection-shaped question should not require retrieval by default")
	}
}

func TestSynthesizeTaskState_WorkspaceVaultFollowupStaysInspectionTask(t *testing.T) {
	result := SynthesizeTaskState("What about the vault in your workspace?", 2, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("workspace vault follow-up should not require retrieval by default")
	}
}

func TestSynthesizeTaskState_DesktopVaultSummaryUsesInspectionTaskPath(t *testing.T) {
	result := SynthesizeTaskState("Please give me the briefest summary you can of the contents of the vault on my Desktop.", 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("desktop vault summary should not require retrieval by default")
	}
}

func TestSynthesizeTaskState_PathProjectListingUsesInspectionTaskPath(t *testing.T) {
	result := SynthesizeTaskState("What about a list of the projects in /Users/jmachen/code?", 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("path-shaped project listing should not require retrieval by default")
	}
}

func TestSynthesizeTaskState_TildeDistributionUsesInspectionTaskPath(t *testing.T) {
	result := SynthesizeTaskState("give me the file distribution in the folder ~", 1, nil)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("tilde-distribution inspection should not require retrieval by default")
	}
}
