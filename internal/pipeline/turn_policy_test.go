package pipeline

import (
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/llm"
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
	leans := TurnClassification{Classified: true, SchedulingMargin: TurnSchedulingThreshold + 0.1}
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

	// A scheduling-leaning head still routes to scheduling even with a write-ish path mention.
	cronPrompt := "set up a cron job every morning to summarize overnight alerts"
	pol3 := DeriveTurnEnvelopePolicyClassified(cronPrompt, syn, BuildPerception(cronPrompt, syn), 1, leans)
	if pol3.ToolProfile != ToolProfileFocusedScheduling {
		t.Fatalf("scheduling-leaning turn must still route to scheduling; got %q", pol3.ToolProfile)
	}
}

func TestDeriveTurnEnvelopePolicy_FuzzySchedulingLeanYieldsToReturnToTopicTurn(t *testing.T) {
	// Live run-6 (continuity_after_blocked_execution): the embedding classifier
	// leaned scheduling on "Return to the original topic..." (recorded
	// turn_policy_reason "direct scheduling..." in two separate failing runs while
	// no keyword list is consulted). The scheduling envelope then armed
	// task_deferral with scheduling-class obligations a discussion answer can
	// never satisfy. A return-to-prior-topic or recall continuation is by
	// definition not a new scheduling task; the fuzzy lean must yield.
	leans := TurnClassification{Classified: true, SchedulingMargin: TurnSchedulingThreshold + 0.1}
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

	// A scheduling-leaning head still routes to scheduling.
	cronPrompt := "set up a cron job every morning to summarize overnight alerts"
	pol3 := DeriveTurnEnvelopePolicyClassified(cronPrompt, syn, BuildPerception(cronPrompt, syn), 1, leans)
	if pol3.ToolProfile != ToolProfileFocusedScheduling {
		t.Fatalf("scheduling-leaning turn must still route to scheduling; got %q", pol3.ToolProfile)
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
	prompt := "Capture the Acme interview prep in a markdown document in my Obsidian vault using the whitepaper at https://kopos.ai."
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
		"Execute only the bounded task below through the normal pipeline, tool, guard, telemetry, and finalization paths.",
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

// TestExpanded_WidensNarrowFocusedEnvelope pins the tool-envelope starvation fix:
// when the model deliberately reaches for a real registered tool that a narrow
// focused envelope withheld, Expanded() must drop the profile restriction and the
// tool cap so the model's expressed tool need is honored on the retry — not only for
// Light budget envelopes. Prod RCA: a "focused delegation" envelope shipped ZERO
// orchestration tools while its reason claimed to retain them, and the grounding
// judge twice certified the model was truthfully blocked. The model's correct
// cognition (it knows which tool it needs) must override the classifier's surface guess.
func TestExpanded_WidensNarrowFocusedEnvelope(t *testing.T) {
	narrow := TurnEnvelopePolicy{
		Weight: TurnWeightStandard, ToolProfile: ToolProfileFocusedScheduling,
		MaxTools: 4, AllowRetryExpansion: true,
	}
	w := narrow.Expanded()
	if w.ToolProfile != ToolProfileDefault {
		t.Errorf("widened envelope must drop the focused profile, got %q", w.ToolProfile)
	}
	if w.MaxTools != 0 {
		t.Errorf("widened envelope must drop the tool cap, got MaxTools=%d", w.MaxTools)
	}
	if w.AllowRetryExpansion {
		t.Error("widened envelope must clear AllowRetryExpansion so the surface widens at most once")
	}
	// Light budget envelope still widens to the standard surface (unchanged behavior).
	if (TurnEnvelopePolicy{Weight: TurnWeightLight, AllowRetryExpansion: true}).Expanded().Weight != TurnWeightStandard {
		t.Error("light envelope must still widen to standard")
	}
	// A full default envelope has nothing to widen — returned unchanged.
	full := TurnEnvelopePolicy{Weight: TurnWeightStandard, ToolProfile: ToolProfileDefault}
	if ex := full.Expanded(); ex.ToolProfile != ToolProfileDefault || ex.MaxTools != 0 {
		t.Error("full default envelope should be unchanged by Expanded()")
	}
}

// TestWidenedSurfaceExcludesAuthorityMutation pins ABORT v1.3.5 finding 2: the widen
// recovers the model's blocked NON-authority tool (write_file) but must NOT newly admit
// an authority-mutating tool (ingest_policy) that the focused envelope deliberately
// confined — the model never reached for authority mutation, and the widen must not lift
// that confinement (it is a focus relaxation, not a security-boundary relaxation).
func TestWidenedSurfaceExcludesAuthorityMutation(t *testing.T) {
	narrow := TurnEnvelopePolicy{Weight: TurnWeightStandard, ToolProfile: ToolProfileFocusedScheduling, MaxTools: 4, AllowRetryExpansion: true}
	w := narrow.Expanded()
	if !w.WidenedSurface {
		t.Fatal("Expanded() must mark the widened surface so the authority-mutation exclusion applies")
	}
	defs := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "ingest_policy"}},
	}
	filtered, _ := filterToolDefsForPolicy(defs, w, map[string]struct{}{})
	got := map[string]bool{}
	for _, d := range filtered {
		got[d.Function.Name] = true
	}
	if !got["write_file"] {
		t.Error("widen must keep the non-authority tool the model needed (write_file)")
	}
	if got["ingest_policy"] {
		t.Error("widen must NOT admit an authority-mutating tool (ingest_policy)")
	}
}

func TestDeriveTurnEnvelopePolicy_SchedulingRoutesByHeadNotKeywords(t *testing.T) {
	// KOP-428: the scheduling keyword list ("cron", "schedule ", "reminder", "ticker")
	// is gone. The LeansScheduling head alone decides. A turn that names the scheduler
	// but that the head does not read as scheduling must not get the scheduling envelope,
	// because a keyword hit is not intent ("what does the word cron mean?"). A turn with
	// no scheduler vocabulary that the head reads as scheduling must get it.
	syn := TaskSynthesis{Intent: "task", Complexity: "moderate", PlannedAction: "execute_directly"}
	below := TurnClassification{Classified: true, SchedulingMargin: TurnSchedulingThreshold - 0.01}
	above := TurnClassification{Classified: true, SchedulingMargin: TurnSchedulingThreshold + 0.01}

	keywordOnly := "set up a cron job every morning to summarize overnight alerts"
	pol := DeriveTurnEnvelopePolicyClassified(keywordOnly, syn, BuildPerception(keywordOnly, syn), 1, below)
	if pol.ToolProfile == ToolProfileFocusedScheduling {
		t.Fatalf("a scheduler keyword without the head lean must not route to scheduling; reason=%q", pol.Reason)
	}

	headOnly := "pause the hourly summary while I'm traveling"
	pol2 := DeriveTurnEnvelopePolicyClassified(headOnly, syn, BuildPerception(headOnly, syn), 1, above)
	if pol2.ToolProfile != ToolProfileFocusedScheduling {
		t.Fatalf("a head-leaning scheduler turn without keywords must route to scheduling; got %q", pol2.ToolProfile)
	}
}

func TestRequestedActionClasses_SchedulingComesFromPolicyEvidence(t *testing.T) {
	// KOP-428: the fallback no longer reads scheduler keywords from the prompt. The turn
	// policy records OperationScheduling in RequiredActionEvidence when it routes a
	// scheduling turn; with no evidence, a cron-worded prompt names no scheduling class.
	ctx := &GuardContext{UserPrompt: "list the cron jobs and remove the quiet ticker"}
	for _, c := range requestedActionClasses(ctx) {
		if c == agenttools.OperationScheduling {
			t.Fatalf("scheduling class must come from policy evidence, not prompt keywords")
		}
	}
	ctx.RequiredActionEvidence = []string{string(agenttools.OperationScheduling)}
	got := requestedActionClasses(ctx)
	if len(got) != 1 || got[0] != agenttools.OperationScheduling {
		t.Fatalf("policy evidence must carry the scheduling class; got %v", got)
	}
}
