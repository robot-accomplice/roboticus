package pipeline

import (
	"context"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/session"
)

func TestDeriveTurnEnvelopePolicy_LightweightConversationalTurn(t *testing.T) {
	policy := DeriveTurnEnvelopePolicy("Greetings, Duncan.", TaskSynthesis{
		Intent:          "conversational",
		Complexity:      "simple",
		RetrievalNeeded: false,
	}, 2)
	if policy.Weight != TurnWeightLight {
		t.Fatalf("weight = %q, want %q", policy.Weight, TurnWeightLight)
	}
	if policy.AllowRetrieval {
		t.Fatal("lightweight policy should disable retrieval on first pass")
	}
	if !policy.LightweightToolSurface {
		t.Fatal("lightweight policy should suppress tools on first pass")
	}
}

func TestDeriveTurnEnvelopePolicy_FuzzySchedulingLeanYieldsToFilesystemObligation(t *testing.T) {
	// Live freeze-break soak: the embedding scheduling classifier scored both an
	// artifact-write turn and an inspection-continuation turn as scheduling-leaning,
	// so the scheduling case preempted the correct routing and the needed
	// filesystem tool was pruned off the surface and rejected. The fuzzy lean must
	// yield to an explicit filesystem obligation; an explicit scheduling keyword
	// still wins.
	leans := TurnClassification{Classified: true, SchedulingVsWebMargin: TurnSchedulingThreshold + 0.1}
	syn := TaskSynthesis{Intent: "task", Complexity: "moderate", PlannedAction: "execute_directly"}

	writePrompt := "Create a short Markdown note at tmp/x.md about a topic and actually write the file."
	pol := DeriveTurnEnvelopePolicyClassified(writePrompt, syn, BuildPerception(writePrompt, syn), 1, leans)
	if pol.ToolProfile == ToolProfileFocusedScheduling || !pol.RequireArtifactWrite {
		t.Fatalf("scheduling-leaning artifact-write turn must route to artifact-write, not scheduling: profile=%q requireArtifactWrite=%v", pol.ToolProfile, pol.RequireArtifactWrite)
	}

	inspectPrompt := "Continue the same task in one sentence and name one docs/testing file you observed."
	pol2 := DeriveTurnEnvelopePolicyClassified(inspectPrompt, syn, BuildPerception(inspectPrompt, syn), 1, leans)
	if pol2.ToolProfile == ToolProfileFocusedScheduling {
		t.Fatalf("scheduling-leaning inspection turn must not route to scheduling: profile=%q", pol2.ToolProfile)
	}

	// An EXPLICIT scheduling keyword still routes to scheduling even with a write-ish path mention.
	cronPrompt := "set up a cron job every morning to summarize overnight alerts"
	pol3 := DeriveTurnEnvelopePolicyClassified(cronPrompt, syn, BuildPerception(cronPrompt, syn), 1, leans)
	if pol3.ToolProfile != ToolProfileFocusedScheduling {
		t.Fatalf("explicit scheduling keyword must still route to scheduling; got %q", pol3.ToolProfile)
	}
}

func TestDeriveTurnEnvelopePolicy_FuzzySchedulingLeanYieldsToReturnToTopicTurn(t *testing.T) {
	// Live run-6 (continuity_after_blocked_execution): the embedding classifier
	// leaned scheduling on "Return to the original topic..." (recorded
	// turn_policy_reason "direct scheduling..." in two separate failing runs while
	// looksLikeSchedulingTask is false). The scheduling envelope then armed
	// task_deferral with scheduling-class obligations a discussion answer can
	// never satisfy. A return-to-prior-topic or recall continuation is by
	// definition not a new scheduling task; the fuzzy lean must yield.
	leans := TurnClassification{Classified: true, SchedulingVsWebMargin: TurnSchedulingThreshold + 0.1}
	syn := TaskSynthesis{Intent: "creative", Complexity: "simple", PlannedAction: "execute_directly"}

	prompt := "Return to the original topic and tell me whether the blocked write changed the continuity-under-interruption recommendation."
	pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, BuildPerception(prompt, syn), 1, leans)
	if pol.ToolProfile == ToolProfileFocusedScheduling {
		t.Fatalf("scheduling-leaning return-to-topic turn must not route to scheduling: profile=%q reason=%q", pol.ToolProfile, pol.Reason)
	}

	recallPrompt := "section, not session. Continue the same task in one sentence and name one docs/testing file you observed."
	pol2 := DeriveTurnEnvelopePolicyClassified(recallPrompt, syn, BuildPerception(recallPrompt, syn), 1, leans)
	if pol2.ToolProfile == ToolProfileFocusedScheduling {
		t.Fatalf("scheduling-leaning recall continuation must not route to scheduling: profile=%q reason=%q", pol2.ToolProfile, pol2.Reason)
	}

	// An EXPLICIT scheduling keyword still routes to scheduling.
	cronPrompt := "set up a cron job every morning to summarize overnight alerts"
	pol3 := DeriveTurnEnvelopePolicyClassified(cronPrompt, syn, BuildPerception(cronPrompt, syn), 1, leans)
	if pol3.ToolProfile != ToolProfileFocusedScheduling {
		t.Fatalf("explicit scheduling keyword must still route to scheduling; got %q", pol3.ToolProfile)
	}
}

func TestDeriveTurnEnvelopePolicy_ArtifactWriteRequiredAcrossClassifiedIntents(t *testing.T) {
	// An explicit artifact-write turn must carry RequireArtifactWrite (-> the
	// write-tool pin) regardless of how synthesis labels the intent. Live
	// freeze-break soak: the write prompt classified as "general", so
	// RequireArtifactWrite was never set and write_file was pruned off the surface.
	prompt := "Create a short Markdown note at tmp/x.md about a topic. Actually write the file and only report success after the write is verified."
	for _, intent := range []string{"task", "general", "conversational"} {
		pol := DeriveTurnEnvelopePolicy(prompt, TaskSynthesis{Intent: intent, Complexity: "moderate", PlannedAction: "respond_directly"}, 2)
		if !pol.RequireArtifactWrite {
			t.Fatalf("intent=%s: artifact-write turn must set RequireArtifactWrite", intent)
		}
		ev := requiredActionEvidenceForTurnPolicy(pol)
		found := false
		for _, e := range ev {
			if e == "artifact_write" {
				found = true
			}
		}
		if !found {
			t.Fatalf("intent=%s: required-action evidence must include artifact_write; got %v", intent, ev)
		}
	}
}

func TestDeriveTurnEnvelopePolicy_InspectionContinuationKeepsToolsNotLightweight(t *testing.T) {
	// A short correction that CONTINUES a filesystem-inspection task. The synthesis
	// reads it as conversational, but it needs read tools to name an observed file.
	// It must NOT collapse to a lightweight/empty surface (2026-06-10 freeze-break
	// soak: correction_semantics — the model called read_file and the loop rejected
	// it as out-of-surface because MaxTools was 0).
	policy := DeriveTurnEnvelopePolicy(
		"section, not session. Continue the same task in one sentence and name one docs/testing file you observed.",
		TaskSynthesis{Intent: "conversational", Complexity: "simple", RetrievalNeeded: false},
		3,
	)
	if policy.LightweightToolSurface || policy.MaxTools == 0 {
		t.Fatalf("inspection continuation must keep a tool surface; got lightweight=%v maxTools=%d", policy.LightweightToolSurface, policy.MaxTools)
	}
	if policy.ToolProfile != ToolProfileFocusedInspection {
		t.Fatalf("inspection continuation should use the focused_inspection profile (pins read tools); got %q", policy.ToolProfile)
	}
}

func TestDeriveTurnEnvelopePolicy_LightweightColloquialGreeting(t *testing.T) {
	policy := DeriveTurnEnvelopePolicy("What's the good word?", TaskSynthesis{
		Intent:          "conversational",
		Complexity:      "simple",
		RetrievalNeeded: false,
	}, 2)
	if policy.Weight != TurnWeightLight {
		t.Fatalf("weight = %q, want %q", policy.Weight, TurnWeightLight)
	}
	if policy.AllowRetrieval {
		t.Fatal("colloquial greeting should not enable retrieval on first pass")
	}
}

func TestDeriveTurnEnvelopePolicy_LightweightWhatsNewGreeting(t *testing.T) {
	policy := DeriveTurnEnvelopePolicy("What's new, Duncan?", TaskSynthesis{
		Intent:          "conversational",
		Complexity:      "simple",
		RetrievalNeeded: false,
	}, 2)
	if policy.Weight != TurnWeightLight {
		t.Fatalf("weight = %q, want %q", policy.Weight, TurnWeightLight)
	}
	if policy.AllowRetrieval {
		t.Fatal("what's-new greeting should not enable retrieval on first pass")
	}
	if !policy.LightweightToolSurface {
		t.Fatal("what's-new greeting should suppress tools on first pass")
	}
}

func TestDeriveTurnEnvelopePolicy_SimpleDirectTaskUsesFocusedEnvelope(t *testing.T) {
	policy := DeriveTurnEnvelopePolicy("Create a new Obsidian note for today's meeting.", TaskSynthesis{
		Intent:          "task",
		Complexity:      "simple",
		PlannedAction:   "execute_directly",
		RetrievalNeeded: false,
	}, 2)
	if policy.Weight != TurnWeightStandard {
		t.Fatalf("weight = %q, want %q", policy.Weight, TurnWeightStandard)
	}
	if policy.AllowRetrieval {
		t.Fatal("simple direct task should not enable retrieval by default")
	}
	if policy.LightweightToolSurface {
		t.Fatal("simple direct task should retain a focused tool surface, not suppress tools entirely")
	}
	if policy.MaxTools != 6 {
		t.Fatalf("max tools = %d, want 6", policy.MaxTools)
	}
	if !policy.RequireArtifactWrite {
		t.Fatal("simple direct vault authoring should require artifact-writing proof")
	}
	if policy.AllowAuthorityMutation {
		t.Fatal("simple direct vault authoring should not expose authority mutation tools")
	}
	if policy.ToolProfile != ToolProfileFocusedAuthoring {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedAuthoring)
	}
}

func TestDeriveTurnEnvelopePolicy_CaptureMarkdownInVaultRequiresArtifactWrite(t *testing.T) {
	prompt := "Let's start by capturing everything you've just said in a markdown document in my obsidian vault."
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if synthesis.Intent != "task" {
		t.Fatalf("intent = %q, want task", synthesis.Intent)
	}
	if !policy.RequireArtifactWrite {
		t.Fatal("capture-to-vault prompt should require artifact-writing proof")
	}
	if policy.ToolProfile != ToolProfileFocusedAuthoring {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedAuthoring)
	}
}

func TestDeriveTurnEnvelopePolicy_ExplicitSubagentDelegationUsesDelegationProfile(t *testing.T) {
	// An explicit "delegate to a sub-agent" turn must keep the orchestration
	// tools reachable. The "compile a ... report" phrasing previously mis-routed
	// the turn into a web-read/authoring envelope whose per-turn filter stripped
	// every orchestration tool, so the model thrashed trying to load tools that
	// were dropped from its surface each iteration. Routing to the delegation
	// profile is the systemic fix at the classification source.
	prompt := "Please delegate a deep research task to one of your sub-agents to compile a 20-page competitive analysis report, run it to completion in the background, and confirm to me once it's finished and saved."
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if policy.ToolProfile != ToolProfileFocusedDelegation {
		t.Fatalf("tool profile = %q, want %q (explicit sub-agent delegation must not be mis-routed to a web-read/authoring envelope that strips orchestration tools)", policy.ToolProfile, ToolProfileFocusedDelegation)
	}
}

func TestToolAllowedForPolicy_DelegationProfileAdmitsOrchestrationTools(t *testing.T) {
	policy := TurnEnvelopePolicy{ToolProfile: ToolProfileFocusedDelegation}
	for _, name := range []string{"orchestrate-subagents", "compose-subagent", "get_subagent_status", "list-subagent-roster"} {
		if !toolAllowedForPolicy(name, policy) {
			t.Errorf("delegation profile must admit %q; surfacing the orchestration tools is the whole point of the envelope", name)
		}
	}
	// An unrelated artifact-write tool must not pollute the focused delegation surface.
	if toolAllowedForPolicy("write_file", policy) {
		t.Error("delegation profile should not admit unrelated artifact-write tools")
	}
}

func TestFilterToolDefsForPolicy_DelegationProfileKeepsSubagentTools(t *testing.T) {
	defs := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "orchestrate-subagents"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "compose-subagent"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}
	policy := TurnEnvelopePolicy{ToolProfile: ToolProfileFocusedDelegation, MaxTools: 8}
	filtered, _ := filterToolDefsForPolicy(defs, policy, map[string]struct{}{})
	got := map[string]bool{}
	for _, d := range filtered {
		got[d.Function.Name] = true
	}
	if !got["orchestrate-subagents"] || !got["compose-subagent"] {
		t.Fatalf("delegation profile must retain orchestration tools; got %v", got)
	}
	if got["write_file"] {
		t.Error("delegation profile should drop unrelated artifact-write tools")
	}
}

func TestFilterToolDefsForPolicy_PreservesRequestToolsBootstrapWithoutPin(t *testing.T) {
	// request_tools is the universal catalog-hydration bootstrap. A focused
	// profile must never filter it out — even unpinned — or the model can see
	// catalog tools yet never load them. Live regression: the delegation turn
	// had orchestrate-subagents in the catalog but request_tools was rejected
	// off the surface, so the model could never hydrate it and thrashed.
	defs := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "request_tools"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}
	policy := TurnEnvelopePolicy{ToolProfile: ToolProfileFocusedDelegation, MaxTools: 8}
	filtered, _ := filterToolDefsForPolicy(defs, policy, map[string]struct{}{})
	got := map[string]bool{}
	for _, d := range filtered {
		got[d.Function.Name] = true
	}
	if !got["request_tools"] {
		t.Fatal("request_tools (catalog bootstrap) must survive focused-profile filtering even without a pin")
	}
}

func TestDeriveTurnEnvelopePolicy_WebSourcedVaultAuthoringKeepsWriteObligation(t *testing.T) {
	prompt := "Capture the Acme interview prep in a markdown document in my Obsidian vault using the whitepaper at https://roboticus.ai."
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if !policy.RequireArtifactWrite {
		t.Fatal("web-sourced vault authoring should still require artifact-writing proof")
	}
	if policy.ToolProfile != ToolProfileFocusedAnalysisAuthoring {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedAnalysisAuthoring)
	}
	if policy.MaxTools != 8 {
		t.Fatalf("max tools = %d, want 8", policy.MaxTools)
	}
}

func TestDeriveTurnEnvelopePolicy_PathOnlyArtifactRetryKeepsWriteObligation(t *testing.T) {
	prompt := "Please retry using the explicit path tmp/acme-interview-prep-soak.md."
	synthesis := SynthesizeTaskState(prompt, 2, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 2)

	if synthesis.Intent != "task" {
		t.Fatalf("intent = %q, want task", synthesis.Intent)
	}
	if synthesis.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", synthesis.PlannedAction)
	}
	if !policy.RequireArtifactWrite {
		t.Fatal("path-only artifact retry should require artifact-writing proof")
	}
	if policy.ToolProfile != ToolProfileFocusedAuthoring {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedAuthoring)
	}
}

func TestDeriveTurnEnvelopePolicy_GenericToolDemonstrationUsesFocusedEnvelope(t *testing.T) {
	prompt := "Tell me about the tools you can use, pick one at random, and use it."
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if policy.Weight != TurnWeightStandard {
		t.Fatalf("weight = %q, want %q", policy.Weight, TurnWeightStandard)
	}
	if policy.AllowRetrieval {
		t.Fatal("generic tool demonstration should not widen into memory retrieval")
	}
	if policy.ToolProfile != ToolProfileFocusedToolDemonstration {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedToolDemonstration)
	}
	if policy.MaxTools != 8 {
		t.Fatalf("max tools = %d, want 8", policy.MaxTools)
	}
}

func TestDeriveTurnEnvelopePolicy_AgencyWrapperDoesNotLookLikeGenericToolDemonstration(t *testing.T) {
	prompt := strings.Join([]string{
		"Autonomous agency action approved by runtime policy.",
		"Execute only the bounded task below through the normal pipeline, tool, guard, verifier, telemetry, and finalization paths.",
		"If execution is blocked, report the concrete blocker instead of inventing completion.",
		"",
		"Candidate: Review stale high-priority task state and summarize the next safe step.",
		"Scope: memory",
		"Action class: summarize",
		"Policy disposition: execute_allowed",
		"Policy reason: proactive summary is within configured agency scope",
	}, "\n")
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if policy.ToolProfile == ToolProfileFocusedToolDemonstration {
		t.Fatalf("agency wrapper was misclassified as %q", policy.ToolProfile)
	}
}

func TestDeriveTurnEnvelopePolicy_VerboseSingleStepAuthoringStillUsesFocusedEnvelope(t *testing.T) {
	prompt := "Create a new Obsidian note named codex-live-test-2.md in the vault containing exactly: # Codex Live Test 2. Use the Obsidian vault tool if you have it. Do not ask for confirmation."
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if synthesis.Intent != "task" {
		t.Fatalf("intent = %q, want task", synthesis.Intent)
	}
	if synthesis.Complexity != "simple" {
		t.Fatalf("complexity = %q, want simple", synthesis.Complexity)
	}
	if synthesis.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", synthesis.PlannedAction)
	}
	if policy.Weight != TurnWeightStandard {
		t.Fatalf("weight = %q, want %q", policy.Weight, TurnWeightStandard)
	}
	if policy.AllowRetrieval {
		t.Fatal("verbose single-step authoring should not enable retrieval")
	}
	if policy.MaxTools != 6 {
		t.Fatalf("max tools = %d, want 6", policy.MaxTools)
	}
	if !policy.RequireArtifactWrite {
		t.Fatal("verbose single-step authoring should still require artifact-writing proof")
	}
	if policy.AllowAuthorityMutation {
		t.Fatal("verbose single-step authoring should not allow authority mutation")
	}
	if policy.ToolProfile != ToolProfileFocusedAuthoring {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedAuthoring)
	}
}

func TestDeriveTurnEnvelopePolicy_BoundedMultiArtifactAuthoringUsesFocusedEnvelope(t *testing.T) {
	prompt := "In the Obsidian vault, create two notes: project-bootstrap-check.md and project-bootstrap-actions.md. The first note should contain exactly: # Project Bootstrap Check. The second note should contain exactly: # Project Bootstrap Actions."
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if synthesis.Intent != "task" {
		t.Fatalf("intent = %q, want task", synthesis.Intent)
	}
	if synthesis.Complexity != "moderate" {
		t.Fatalf("complexity = %q, want moderate", synthesis.Complexity)
	}
	if synthesis.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", synthesis.PlannedAction)
	}
	if policy.Weight != TurnWeightStandard {
		t.Fatalf("weight = %q, want %q", policy.Weight, TurnWeightStandard)
	}
	if policy.AllowRetrieval {
		t.Fatal("bounded multi-artifact authoring should not enable retrieval")
	}
	if policy.MaxTools != 6 {
		t.Fatalf("max tools = %d, want 6", policy.MaxTools)
	}
	if !policy.RequireArtifactWrite {
		t.Fatal("bounded multi-artifact authoring should still require artifact-writing proof")
	}
	if policy.AllowAuthorityMutation {
		t.Fatal("bounded multi-artifact authoring should not allow authority mutation")
	}
	if policy.ToolProfile != ToolProfileFocusedAuthoring {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedAuthoring)
	}
}

func TestDeriveTurnEnvelopePolicy_SchedulingTurnUsesFocusedSchedulingEnvelope(t *testing.T) {
	policy := DeriveTurnEnvelopePolicy("schedule a cron job that runs every 5 minutes and tell me exactly what was scheduled", TaskSynthesis{
		Intent:          "task",
		Complexity:      "simple",
		PlannedAction:   "execute_directly",
		RetrievalNeeded: false,
	}, 2)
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
	synthesis := SynthesizeTaskState(prompt, 2, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 2)
	if policy.ToolProfile != ToolProfileFocusedScheduling {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedScheduling)
	}
	if isUnderspecifiedCronCreate(prompt) {
		t.Fatal("cron inventory must not be treated as under-specified cron creation")
	}
}

func TestDeriveTurnEnvelopePolicy_SchedulingAliasFollowupStaysFocusedSchedulingEnvelope(t *testing.T) {
	prompt := "Create the quiet ticker now and tell me exactly what was scheduled."
	synthesis := SynthesizeTaskState(prompt, 5, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 5)
	if synthesis.Intent != "task" {
		t.Fatalf("intent = %q, want task", synthesis.Intent)
	}
	if policy.ToolProfile != ToolProfileFocusedScheduling {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, ToolProfileFocusedScheduling)
	}
}

func TestDeriveTurnEnvelopePolicy_FilesystemInspectionUsesFocusedInspectionEnvelope(t *testing.T) {
	policy := DeriveTurnEnvelopePolicy("Count markdown files recursively in the target docs dir and return only the number.", TaskSynthesis{
		Intent:          "task",
		Complexity:      "simple",
		PlannedAction:   "execute_directly",
		RetrievalNeeded: false,
	}, 2)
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
	prompt := "What's in your vault right now?"
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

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
	prompt := "What about a list of the projects in /Users/jmachen/code?"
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
	prompt := "Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code. Then provide me with a summary of the alignment between architecture documentation and code implementation."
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
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

	if synthesis.Intent != "code" {
		t.Fatalf("intent = %q, want code", synthesis.Intent)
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
	synthesis := SynthesizeTaskState(prompt, 1, nil)
	policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)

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
	got := DeriveTurnEnvelopePolicy("Can you use the Playwright MCP to surf the page?", synthesis, 5)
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
			got := DeriveTurnEnvelopePolicy(prompt, synthesis, 1)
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
	sess.AddUserMessage("Duncan, please check the current weather for Meyrin, Switzerland and Geneva to Dubai flight disruptions today.")
	sess.AddAssistantMessage("I searched the wrong place.", nil)
	correction := "I think we have our wires crossed. I asked for Meyrin, M-E-Y-R-I-N. There is no Tehran Switzerland."

	policyContent := EffectiveTurnPolicyContent(correction, sess)
	if policyContent == correction {
		t.Fatal("correction did not inherit prior live-info context")
	}
	synthesis := SynthesizeTaskState(correction, 2, []string{"web search current weather forecast news flight status"})
	got := DeriveTurnEnvelopePolicyWithPerception(policyContent, synthesis, BuildPerception(policyContent, synthesis), 2)
	if got.ToolProfile != ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want %q", got.ToolProfile, ToolProfileFocusedWebRead)
	}
	if got.LightweightToolSurface {
		t.Fatal("live-info correction must not suppress web-read tools")
	}
}

func TestEffectiveTurnPolicyContent_SpelledPlaceCorrectionInheritsFreshExternalObligation(t *testing.T) {
	sess := session.New("s1", "default", "Duncan")
	sess.AddUserMessage("Duncan, tell me about the weather for the next week in Marin, Switzerland, and what impact if any it might have on flights from Geneva to Dubai.")
	sess.AddAssistantMessage("I checked the wrong place.", nil)
	correction := "The town name is Merin, M-E-Y-R-I-N, not M-A-Y-R-I-N."

	policyContent := EffectiveTurnPolicyContent(correction, sess)
	if policyContent == correction {
		t.Fatal("spelled place correction did not inherit prior live-info context")
	}
	if !strings.Contains(policyContent, "flights from Geneva to Dubai") {
		t.Fatalf("policy content did not retain prior live-info request: %q", policyContent)
	}
	synthesis := SynthesizeTaskState(correction, 2, []string{"web search current weather forecast flight status"})
	got := DeriveTurnEnvelopePolicyWithPerception(policyContent, synthesis, BuildPerception(policyContent, synthesis), 2)
	if got.ToolProfile != ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want %q", got.ToolProfile, ToolProfileFocusedWebRead)
	}
}

func TestEffectiveTurnPolicyContent_GreetingDoesNotInheritFreshExternalObligation(t *testing.T) {
	sess := session.New("s1", "default", "Duncan")
	sess.AddUserMessage("What is the current weather in Meyrin, Switzerland?")
	sess.AddAssistantMessage("It looks stormy.", nil)
	greeting := "Hello Duncan, how are you?"

	if got := EffectiveTurnPolicyContent(greeting, sess); got != greeting {
		t.Fatalf("greeting inherited prior live-info context: %q", got)
	}
}

func TestDeriveTurnEnvelopePolicy_DatasetContinuationKeepsWebReadSurface(t *testing.T) {
	sess := session.New("s1", "default", "Duncan")
	sess.AddUserMessage("Perhaps you can help me plan for my trip by giving me a breakdown of weather and political conditions at either end of my journey and telling me how they might impact my flights and packing.")
	sess.AddAssistantMessage("Mind filling in the blanks?\n\n1. Departure city\n2. Exact travel date", nil)
	sess.AddUserMessage("I live in Geneva, Switzerland and will likely depart on Thursday or Friday of this week")
	sess.AddAssistantMessage("Got it — Geneva to Dubai, departing Thursday May 28 or Friday May 29.\n\nI can look up flights, weather, visa requirements, or anything else you need for the trip. Want me to start with flight options on those two days?", nil)
	expanded, correction := ContextualizeShortFollowup(sess, "give me the whole dataset")
	if correction {
		t.Fatal("dataset continuation should not be classified as correction")
	}

	synthesis := SynthesizeTaskState(expanded, 5, []string{"web search current weather flight status travel"})
	policyContent := EffectiveTurnPolicyContent(expanded, sess)
	got := DeriveTurnEnvelopePolicyWithPerception(policyContent, synthesis, BuildPerception(policyContent, synthesis), 5)

	if got.ToolProfile != ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want %q", got.ToolProfile, ToolProfileFocusedWebRead)
	}
	if got.LightweightToolSurface {
		t.Fatal("dataset continuation with live travel data must not suppress web-read tools")
	}
}

func TestEffectiveTurnPolicyContent_DatasetContinuationInheritsPriorLiveInfo(t *testing.T) {
	sess := session.New("s1", "default", "Duncan")
	prior := "Perhaps you can help me plan for my trip by giving me a breakdown of weather and political conditions at either end of my journey and telling me how they might impact my flights and packing."
	sess.AddUserMessage(prior)
	sess.AddAssistantMessage("I need your destination before I can pull the live data.", nil)
	sess.AddUserMessage("I live in Geneva, Switzerland and will likely depart on Thursday or Friday of this week.")
	sess.AddAssistantMessage("I still need the destination before I can look up current weather, travel advisories, and flight impact.", nil)

	got := EffectiveTurnPolicyContent("Give me the whole dataset, including sources.", sess)

	if !strings.Contains(got, priorLiveInfoPolicyNote) {
		t.Fatalf("policy content did not mark inherited live-info context: %q", got)
	}
	if !strings.Contains(got, "weather and political conditions") || !strings.Contains(got, "impact my flights") {
		t.Fatalf("policy content did not preserve prior live-info task: %q", got)
	}
	synthesis := SynthesizeTaskState(got, 5, []string{"web search current weather flight status travel"})
	policy := DeriveTurnEnvelopePolicyWithPerception(got, synthesis, BuildPerception(got, synthesis), 5)
	if policy.ToolProfile != ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want %q", policy.ToolProfile, ToolProfileFocusedWebRead)
	}
}

func TestApplyToolPolicy_FocusedWebReadExcludesRuntimeContext(t *testing.T) {
	sess := session.New("sess-web-focused", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		pinned: []string{"browser_snapshot", "browser_navigate"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "search_memories"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "browser_snapshot"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "browser_navigate"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 4, EmbeddingStatus: "ok"}, nil
		},
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:         TurnWeightStandard,
		ToolProfile:    ToolProfileFocusedWebRead,
		AllowRetrieval: false,
		MaxTools:       6,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := toolDefNamesForPolicy(sess.SelectedToolDefs())
	if containsString(got, "get_runtime_context") {
		t.Fatalf("selected tools = %v, want runtime self-inspection excluded", got)
	}
	if containsString(got, "search_memories") {
		t.Fatalf("selected tools = %v, want memory retrieval excluded", got)
	}
	if !containsString(got, "browser_snapshot") || !containsString(got, "browser_navigate") {
		t.Fatalf("selected tools = %v, want browser tools preserved", got)
	}
	if stats.CandidatesSelected != 2 {
		t.Fatalf("selected count = %d, want 2", stats.CandidatesSelected)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyFocusedSchedulingPinsSchedulingTools(t *testing.T) {
	sess := session.New("sess-schedule", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_memories"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "cron"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:              TurnWeightStandard,
		MaxTools:            4,
		ToolProfile:         ToolProfileFocusedScheduling,
		AllowRetryExpansion: true,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := sess.SelectedToolDefs()
	if len(got) != 2 {
		t.Fatalf("selected tools = %d, want 2", len(got))
	}
	if got[0].Function.Name != "cron" || got[1].Function.Name != "get_runtime_context" {
		t.Fatalf("unexpected focused scheduling tool order: %+v", got)
	}
	if stats.CandidatesSelected != 2 {
		t.Fatalf("candidates selected = %d, want 2", stats.CandidatesSelected)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyFocusedInspectionPinsFilesystemTools(t *testing.T) {
	sess := session.New("sess-inspect", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_memories"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "glob_files"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:              TurnWeightStandard,
		MaxTools:            4,
		ToolProfile:         ToolProfileFocusedInspection,
		AllowRetryExpansion: true,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := sess.SelectedToolDefs()
	if len(got) != 4 {
		t.Fatalf("selected tools = %d, want 4", len(got))
	}
	if got[0].Function.Name != "glob_files" {
		t.Fatalf("first tool = %q, want glob_files", got[0].Function.Name)
	}
	if got[1].Function.Name != "list_directory" {
		t.Fatalf("second tool = %q, want list_directory", got[1].Function.Name)
	}
	if got[2].Function.Name != "read_file" {
		t.Fatalf("third tool = %q, want read_file", got[2].Function.Name)
	}
	if got[3].Function.Name != "get_runtime_context" {
		t.Fatalf("fourth tool = %q, want get_runtime_context", got[3].Function.Name)
	}
	if stats.CandidatesSelected != 4 {
		t.Fatalf("selected count = %d, want 4", stats.CandidatesSelected)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyFocusedAnalysisAuthoringPinsInspectionAndWriteTools(t *testing.T) {
	sess := session.New("sess-report", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_memories"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "inventory_projects"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "glob_files"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "compose-subagent"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:              TurnWeightStandard,
		MaxTools:            8,
		ToolProfile:         ToolProfileFocusedAnalysisAuthoring,
		AllowRetryExpansion: true,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := sess.SelectedToolDefs()
	if len(got) != 8 {
		t.Fatalf("selected tools = %d, want 8", len(got))
	}
	wantOrder := []string{"inventory_projects", "list_directory", "bash", "search_files", "glob_files", "read_file", "write_file", "get_runtime_context"}
	for i, want := range wantOrder {
		if got[i].Function.Name != want {
			t.Fatalf("tool[%d] = %q, want %q", i, got[i].Function.Name, want)
		}
	}
	if stats.CandidatesSelected != 8 {
		t.Fatalf("selected count = %d, want 8", stats.CandidatesSelected)
	}
}

type countingPolicyPruner struct {
	calls   int
	fn      func(context.Context, *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error)
	pinned  []string
	pinFunc func(*session.Session) []string
}

func (p *countingPolicyPruner) PruneTools(ctx context.Context, sess *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
	if p.fn != nil {
		return p.fn(ctx, sess)
	}
	p.calls++
	return []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "web_search"}}}, agenttools.ToolSearchStats{
		CandidatesSelected: 1,
		EmbeddingStatus:    "ok",
	}, nil
}

func (p *countingPolicyPruner) AlwaysIncluded(sess *session.Session) []string {
	if p.pinFunc != nil {
		return p.pinFunc(sess)
	}
	return p.pinned
}

func toolDefNamesForPolicy(defs []llm.ToolDef) []string {
	out := make([]string, 0, len(defs))
	for _, def := range defs {
		out = append(out, def.Function.Name)
	}
	return out
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// TestApplyToolPolicy_PinSurvivesProfileAdmitList verifies the v1.0.8
// admission contract: when a tool name is operator-pinned via the
// pruner's AlwaysIncluder surface, the policy stage MUST NOT drop it
// even if the per-profile OperationClass admit list would normally
// reject it. Authority-mutating tools remain the one explicit
// exception (covered by AuthorityMutationOverridesPin below).
func TestApplyToolPolicy_PinSurvivesProfileAdmitList(t *testing.T) {
	sess := session.New("sess-pin-admit", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		pinned: []string{"orchestrate-subagents"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "orchestrate-subagents"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 2, EmbeddingStatus: "ok"}, nil
		},
	}
	_, err := (TurnEnvelopePolicy{
		Weight:      TurnWeightStandard,
		MaxTools:    4,
		ToolProfile: ToolProfileFocusedInspection,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := sess.SelectedToolDefs()
	names := make(map[string]bool, len(got))
	for _, d := range got {
		names[d.Function.Name] = true
	}
	if !names["orchestrate-subagents"] {
		t.Fatalf("pinned tool dropped by FocusedInspection admit list; got %v", got)
	}
}

// TestApplyToolPolicy_PinSurvivesMaxToolsTruncation verifies that pin
// names returned by the pruner are not silently dropped when the
// post-filter tool count exceeds MaxTools. The pinned name must reach
// the loop's selected surface even if MaxTools requires displacing an
// unpinned candidate.
func TestApplyToolPolicy_PinSurvivesMaxToolsTruncation(t *testing.T) {
	sess := session.New("sess-pin-trunc", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		pinned: []string{"obsidian_write"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "glob_files"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "obsidian_write"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 6, EmbeddingStatus: "ok"}, nil
		},
	}
	_, err := (TurnEnvelopePolicy{
		Weight:                 TurnWeightStandard,
		MaxTools:               3,
		RequireArtifactWrite:   true,
		AllowAuthorityMutation: true,
		ToolProfile:            ToolProfileFocusedAuthoring,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := sess.SelectedToolDefs()
	if len(got) > 3+1 { // allow at most one slot widening to honor the pin
		t.Fatalf("MaxTools truncation produced %d tools, want at most 4", len(got))
	}
	found := false
	for _, d := range got {
		if d.Function.Name == "obsidian_write" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("pin obsidian_write dropped during MaxTools truncation; got %v", got)
	}
}

// TestApplyToolPolicy_AuthorityMutationOverridesPin verifies that
// pinning is NOT a backdoor around the authority-mutation gate. When
// the turn's policy explicitly disallows authority mutation, even a
// pinned name that mutates the authority layer must be removed.
func TestApplyToolPolicy_AuthorityMutationOverridesPin(t *testing.T) {
	sess := session.New("sess-auth-override", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		pinned: []string{"ingest_policy"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "ingest_policy"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "obsidian_write"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 2, EmbeddingStatus: "ok"}, nil
		},
	}
	_, err := (TurnEnvelopePolicy{
		Weight:                 TurnWeightStandard,
		MaxTools:               4,
		RequireArtifactWrite:   true,
		AllowAuthorityMutation: false,
		ToolProfile:            ToolProfileFocusedAuthoring,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	for _, d := range sess.SelectedToolDefs() {
		if d.Function.Name == "ingest_policy" {
			t.Fatalf("pinned authority-mutating tool ingest_policy should be removed when AllowAuthorityMutation=false")
		}
	}
}

func TestApplyToolPolicy_RetrievalExclusionOverridesMemoryPin(t *testing.T) {
	sess := session.New("sess-memory-pin-override", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		pinned: []string{"recall_memory"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "cron"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 3, EmbeddingStatus: "ok"}, nil
		},
	}
	_, err := (TurnEnvelopePolicy{
		Weight:         TurnWeightStandard,
		MaxTools:       4,
		ToolProfile:    ToolProfileFocusedScheduling,
		AllowRetrieval: false,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := toolDefNamesForPolicy(sess.SelectedToolDefs())
	if containsString(got, "recall_memory") {
		t.Fatalf("memory pins should not override focused scheduling retrieval exclusion; got %v", got)
	}
	if !containsString(got, "cron") {
		t.Fatalf("focused scheduling surface should keep cron; got %v", got)
	}
}

func TestApplyToolPolicy_ToolDemonstrationOverridesUnsafePins(t *testing.T) {
	sess := session.New("sess-tool-demo-pin-override", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		pinned: []string{"search_memories", "find_workflow", "orchestrate-subagents", "list-available-skills"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "list-available-skills"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "orchestrate-subagents"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "search_memories"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "find_workflow"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "inventory_projects"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 6, EmbeddingStatus: "ok"}, nil
		},
	}
	_, err := (TurnEnvelopePolicy{
		Weight:         TurnWeightStandard,
		MaxTools:       8,
		ToolProfile:    ToolProfileFocusedToolDemonstration,
		AllowRetrieval: false,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := toolDefNamesForPolicy(sess.SelectedToolDefs())
	if containsString(got, "search_memories") || containsString(got, "find_workflow") ||
		containsString(got, "orchestrate-subagents") || containsString(got, "list-available-skills") {
		t.Fatalf("tool demonstration should exclude memory/delegation/capability-inventory pins; got %v", got)
	}
	if !containsString(got, "inventory_projects") {
		t.Fatalf("tool demonstration should retain bounded non-inventory proof tools; got %v", got)
	}
	if got[0] != "inventory_projects" {
		t.Fatalf("first tool = %q, want inventory_projects ahead of inventory tools; got %v", got[0], got)
	}
}

func TestApplyToolPolicy_FocusedMemoryActionExcludesUnrelatedWebAndWriteTools(t *testing.T) {
	sess := session.New("sess-memory-action", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_subagent_status"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "inventory_projects"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 6, EmbeddingStatus: "ok"}, nil
		},
	}
	_, err := (TurnEnvelopePolicy{
		Weight:         TurnWeightStandard,
		MaxTools:       8,
		ToolProfile:    ToolProfileFocusedMemoryAction,
		AllowRetrieval: true,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := toolDefNamesForPolicy(sess.SelectedToolDefs())
	if containsString(got, "http_fetch") || containsString(got, "write_file") {
		t.Fatalf("memory action should exclude unrelated web/write tools; got %v", got)
	}
	for _, want := range []string{"recall_memory", "get_runtime_context", "get_subagent_status", "inventory_projects"} {
		if !containsString(got, want) {
			t.Fatalf("memory action should retain %s; got %v", want, got)
		}
	}
	if got[0] != "recall_memory" {
		t.Fatalf("first tool = %q, want recall_memory; got %v", got[0], got)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyStandardUsesPruner(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	stats, err := (TurnEnvelopePolicy{
		Weight: TurnWeightStandard,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	if pruner.calls != 1 {
		t.Fatalf("pruner calls = %d, want 1", pruner.calls)
	}
	if got := len(sess.SelectedToolDefs()); got != 1 {
		t.Fatalf("selected tools = %d, want 1", got)
	}
	if stats.CandidatesSelected != 1 {
		t.Fatalf("candidates selected = %d, want 1", stats.CandidatesSelected)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyCapsFocusedToolSurface(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "a"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "b"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "c"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "d"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "e"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "f"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "g"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}
	stats, err := (TurnEnvelopePolicy{
		Weight:   TurnWeightStandard,
		MaxTools: 6,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	if got := len(sess.SelectedToolDefs()); got != 6 {
		t.Fatalf("selected tools = %d, want 6", got)
	}
	if stats.CandidatesSelected != 6 {
		t.Fatalf("candidates selected = %d, want 6", stats.CandidatesSelected)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyFiltersAuthorityMutationForArtifactWriteTurn(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "ingest_policy"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "obsidian_write"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:                 TurnWeightStandard,
		MaxTools:               6,
		RequireArtifactWrite:   true,
		AllowAuthorityMutation: false,
		ToolProfile:            ToolProfileFocusedAuthoring,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}

	got := sess.SelectedToolDefs()
	if len(got) != 2 {
		t.Fatalf("selected tools = %d, want 2", len(got))
	}
	if got[0].Function.Name != "obsidian_write" {
		t.Fatalf("first tool = %q, want obsidian_write", got[0].Function.Name)
	}
	if got[1].Function.Name != "get_runtime_context" {
		t.Fatalf("second tool = %q, want get_runtime_context", got[1].Function.Name)
	}
	for _, def := range got {
		switch def.Function.Name {
		case "ingest_policy", "recall_memory":
			t.Fatalf("%s should be filtered out on focused artifact-write turn without retrieval", def.Function.Name)
		}
	}
	if stats.CandidatesSelected != 2 {
		t.Fatalf("candidates selected = %d, want 2", stats.CandidatesSelected)
	}
	if stats.CandidatesPruned != 2 {
		t.Fatalf("candidates pruned = %d, want 2", stats.CandidatesPruned)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyFocusedAuthoringKeepsMemoryOnlyWhenRetrievalNeeded(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "obsidian_write"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "list-open-tasks"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:                 TurnWeightStandard,
		MaxTools:               6,
		AllowRetrieval:         true,
		RequireArtifactWrite:   true,
		AllowAuthorityMutation: false,
		ToolProfile:            ToolProfileFocusedAuthoring,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}

	got := sess.SelectedToolDefs()
	if len(got) != 3 {
		t.Fatalf("selected tools = %d, want 3", len(got))
	}
	if got[0].Function.Name != "obsidian_write" {
		t.Fatalf("first tool = %q, want obsidian_write", got[0].Function.Name)
	}
	if got[1].Function.Name != "get_runtime_context" {
		t.Fatalf("second tool = %q, want get_runtime_context", got[1].Function.Name)
	}
	if got[2].Function.Name != "recall_memory" {
		t.Fatalf("third tool = %q, want recall_memory", got[2].Function.Name)
	}
	if stats.CandidatesSelected != 3 {
		t.Fatalf("candidates selected = %d, want 3", stats.CandidatesSelected)
	}
	if stats.CandidatesPruned != 1 {
		t.Fatalf("candidates pruned = %d, want 1", stats.CandidatesPruned)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyFocusedAuthoringKeepsArtifactReadForSourceBackedTurn(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:                 TurnWeightStandard,
		MaxTools:               6,
		AllowRetrieval:         false,
		RequireArtifactWrite:   true,
		AllowAuthorityMutation: false,
		ToolProfile:            ToolProfileFocusedAuthoring,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}

	got := sess.SelectedToolDefs()
	if len(got) != 3 {
		t.Fatalf("selected tools = %d, want 3", len(got))
	}
	if got[0].Function.Name != "write_file" {
		t.Fatalf("first tool = %q, want write_file", got[0].Function.Name)
	}
	if got[1].Function.Name != "read_file" {
		t.Fatalf("second tool = %q, want read_file", got[1].Function.Name)
	}
	if got[2].Function.Name != "get_runtime_context" {
		t.Fatalf("third tool = %q, want get_runtime_context", got[2].Function.Name)
	}
	if stats.CandidatesPruned != 1 {
		t.Fatalf("candidates pruned = %d, want 1", stats.CandidatesPruned)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyWebSourcedAuthoringKeepsWebAndWriteTools(t *testing.T) {
	sess := session.New("sess-web-authoring", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "fetch_url"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "web_search"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "obsidian_write"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:                 TurnWeightStandard,
		MaxTools:               8,
		AllowRetrieval:         false,
		RequireArtifactWrite:   true,
		AllowAuthorityMutation: false,
		ToolProfile:            ToolProfileFocusedAnalysisAuthoring,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}

	got := toolDefNamesForPolicy(sess.SelectedToolDefs())
	for _, want := range []string{"http_fetch", "fetch_url", "web_search", "obsidian_write", "write_file", "get_runtime_context"} {
		if !containsString(got, want) {
			t.Fatalf("selected tools = %v, want %q retained", got, want)
		}
	}
	if containsString(got, "bash") {
		t.Fatalf("artifact-required web-sourced authoring must not admit untyped shell write workarounds, got %v", got)
	}
	if containsString(got, "recall_memory") {
		t.Fatalf("retrieval-disabled web-sourced authoring should prune memory reads, got %v", got)
	}
	if stats.CandidatesPruned != 2 {
		t.Fatalf("candidates pruned = %d, want 2", stats.CandidatesPruned)
	}
}

func TestMaybeExpandTurnEnvelope_KeepsLightweightForOffTopicSocialTurn(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	sess.SetSelectedToolDefs([]llm.ToolDef{})
	policy := TurnEnvelopePolicy{
		Weight:                 TurnWeightLight,
		ContextBudget:          1536,
		AllowRetrieval:         false,
		LightweightToolSurface: true,
		AllowRetryExpansion:    true,
		Reason:                 "simple conversational turn should start with a minimal envelope",
	}
	pipe := &Pipeline{}

	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{
			Code:   "off_topic_social_turn",
			Detail: "social turn drifted into operational status",
		}},
	}

	got := pipe.maybeExpandTurnEnvelope(context.Background(), sess, policy, result, nil)
	if got.Weight != TurnWeightLight {
		t.Fatalf("weight = %q, want %q", got.Weight, TurnWeightLight)
	}
	if !got.LightweightToolSurface {
		t.Fatal("social-turn retry should keep lightweight tool surface")
	}
	if len(sess.SelectedToolDefs()) != 0 {
		t.Fatalf("selected tools = %d, want 0", len(sess.SelectedToolDefs()))
	}
}

func TestShouldKeepSocialTurnAmbientContextMinimal(t *testing.T) {
	if !shouldKeepSocialTurnAmbientContextMinimal(
		TurnEnvelopePolicy{Weight: TurnWeightLight},
		TaskSynthesis{Intent: "conversational"},
	) {
		t.Fatal("expected lightweight conversational turn to keep ambient context minimal")
	}
	if shouldKeepSocialTurnAmbientContextMinimal(
		TurnEnvelopePolicy{Weight: TurnWeightStandard},
		TaskSynthesis{Intent: "conversational"},
	) {
		t.Fatal("standard conversational turn should not force minimal ambient context")
	}
	if shouldKeepSocialTurnAmbientContextMinimal(
		TurnEnvelopePolicy{Weight: TurnWeightLight},
		TaskSynthesis{Intent: "question"},
	) {
		t.Fatal("light non-conversational turn should not force minimal ambient context")
	}
}

// TestFilterToolDefsForFocusedWebRead_KeepsRequestToolsBootstrap verifies that the
// focused web-read profile keeps web-read tools AND the request_tools hydration
// bootstrap (while still dropping other non-web tools). Dropping request_tools
// strands interactive web turns: the model can navigate (browser_navigate is
// web-read) but can never load the execution tools it needs (browser_click is not
// web-read) because the only way to hydrate them — request_tools — was gone.
func TestFilterToolDefsForFocusedWebRead_KeepsRequestToolsBootstrap(t *testing.T) {
	defs := []llm.ToolDef{
		{Function: llm.ToolFuncDef{Name: "http_fetch"}},    // web-read -> keep
		{Function: llm.ToolFuncDef{Name: "request_tools"}}, // pinned floor -> keep
		{Function: llm.ToolFuncDef{Name: "write_file"}},    // neither -> drop
	}
	got, removed := filterToolDefsForFocusedWebRead(defs)
	names := map[string]bool{}
	for _, d := range got {
		names[d.Function.Name] = true
	}
	if !names["request_tools"] {
		t.Error("focused web-read must keep the pinned request_tools hydration bootstrap")
	}
	if !names["http_fetch"] {
		t.Error("focused web-read must keep web-read tools")
	}
	if names["write_file"] {
		t.Error("focused web-read must drop non-web, non-pinned tools")
	}
	if removed != 1 {
		t.Errorf("removed = %d, want 1 (write_file only)", removed)
	}
}
