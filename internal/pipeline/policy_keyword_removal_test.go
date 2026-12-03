package pipeline

import (
	"kopos/internal/pipeline/classify"
	"kopos/internal/pipeline/turntext"
	"strings"
	"testing"
)

// KOP-428 P2a. Three keyword predicates decided routing from prose and are deleted.
// These tests pin the behaviour AFTER the deletion. The fourth test pins the
// delegation predicate that P2a KEEPS, and the reason it stays.

// authorityMutatingToolName is a tool whose operation class is OperationAuthorityWrite.
const authorityMutatingToolName = "ingest_policy"

// TestPolicyNeverAllowsAuthorityMutationFromProse pins the fail-closed direction.
//
// The pipeline field AllowAuthorityMutation is a NAMESAKE of the real gate in
// internal/core/config_service.go. The real gate is fed by an operator confirmation.
// The pipeline field is fed only by requiresExplicitAuthorityMutation, a prose match,
// and its sole effect is to OPEN toolConfinedOutOfSurface. Deleting the prose match
// can therefore only tighten confinement. These prompts carry both a persistence verb
// and an authority target, which is exactly what the deleted predicate matched.
func TestPolicyNeverAllowsAuthorityMutationFromProse(t *testing.T) {
	synthesis := TaskSynthesis{
		Intent:        "task",
		Complexity:    "simple",
		PlannedAction: "execute_directly",
	}
	prompts := []string{
		"Create a Markdown note at tmp/policy.md and persist it to the policy store.",
		"Create a Markdown note at tmp/out.md and record it in canonical memory.",
		"Create a Markdown note at tmp/run.md and promote it to the skill registry.",
		"Create a Markdown note at tmp/f.md and store it in the authority layer.",
	}
	for _, prompt := range prompts {
		policy := DeriveTurnEnvelopePolicyWithPerception(prompt, synthesis, BuildPerception(prompt, synthesis), 1)
		if !policy.RequireArtifactWrite {
			t.Errorf("prompt %q must route to an artifact-write envelope for this test to bind; got profile %q", prompt, policy.ToolProfile)
			continue
		}
		if !toolConfinedOutOfSurface(authorityMutatingToolName, policy) {
			t.Errorf("prompt %q left %q admissible on an artifact-write surface; authority-mutating tools must stay confined whatever the wording", prompt, authorityMutatingToolName)
		}
		if policy.ToolProfile != ToolProfileFocusedAuthoring {
			t.Errorf("prompt %q selected profile %q; an artifact-write turn must take the focused authoring profile once the prose escape hatch is gone", prompt, policy.ToolProfile)
		}
	}
}

// TestDelegationObligationFollowsThePlannerNotThePhrase pins the split that KOP-428
// P2a KEEPS for the delegation route. The phrase selects the tool SURFACE; the
// planner sets the OBLIGATION.
//
// Measured on the live prompt "Please delegate a deep research task to one of your
// sub-agents ...", SynthesizeTaskState returns planned_action = execute_directly.
// The planner therefore cannot select the delegation surface on its own, and
// ToolProfileFocusedDelegation is the only profile that admits the orchestration
// tools. Deleting the phrase predicate would be fail-open, so it stays until a
// trained delegation head replaces it.
func TestDelegationObligationFollowsThePlannerNotThePhrase(t *testing.T) {
	prompt := "Delegate this research to a subagent specialist from the roster."

	direct := TaskSynthesis{Intent: "task", Complexity: "moderate", PlannedAction: "execute_directly"}
	policy := DeriveTurnEnvelopePolicyWithPerception(prompt, direct, BuildPerception(prompt, direct), 1)
	if policy.ToolProfile != ToolProfileFocusedDelegation {
		t.Errorf("the phrase must keep the orchestration surface reachable; got profile %q", policy.ToolProfile)
	}
	if policy.RequireDelegation {
		t.Errorf("a turn the planner marked execute_directly must not carry a delegation obligation")
	}

	planned := TaskSynthesis{Intent: "task", Complexity: "moderate", PlannedAction: "delegate_to_specialist"}
	delegated := DeriveTurnEnvelopePolicyWithPerception(prompt, planned, BuildPerception(prompt, planned), 1)
	if delegated.ToolProfile != ToolProfileFocusedDelegation {
		t.Errorf("planner-decided delegation must keep the delegation profile; got %q", delegated.ToolProfile)
	}
	if !delegated.RequireDelegation {
		t.Errorf("planner-decided delegation must carry the delegation obligation")
	}
}

// TestNoToolDemonstrationProfileFromPhrase pins that a turn phrased as a tool
// demonstration no longer selects a bespoke envelope. The profile carried no
// obligation: it only narrowed the tool surface on a phrase match.
func TestNoToolDemonstrationProfileFromPhrase(t *testing.T) {
	synthesis := TaskSynthesis{Intent: "task", Complexity: "simple", PlannedAction: "execute_directly"}

	// The constant ToolProfileFocusedToolDemonstration is deleted with the predicate,
	// so the pin is a comparison: a phrased demonstration must take the same envelope
	// as a neutral simple task of the same synthesis.
	const neutralPrompt = "Tell me what you did."
	neutral := DeriveTurnEnvelopePolicyWithPerception(neutralPrompt, synthesis, BuildPerception(neutralPrompt, synthesis), 1)

	prompts := []string{
		"Pick one of your tools at random and use it.",
		"Choose a skill and use one to show me what you can do.",
		"Select one tool at random.",
	}
	for _, prompt := range prompts {
		policy := DeriveTurnEnvelopePolicyWithPerception(prompt, synthesis, BuildPerception(prompt, synthesis), 1)
		if policy.ToolProfile != neutral.ToolProfile {
			t.Errorf("prompt %q took profile %q; a tool-demonstration phrase must route like the neutral task, which took %q", prompt, policy.ToolProfile, neutral.ToolProfile)
		}
	}
}

// TestRequiredTiersDoNotVaryWithRiskKeywords pins that the required memory tier
// set is derived from the source of truth, not from prompt risk words. The deleted
// classifyRisk widened the MINIMUM tier set on a keyword match, adding semantic and
// relationship. Nothing else read the verdict, so the widening was recall breadth
// bought with a keyword, not a gate.
//
// The two prompts share an intent, a complexity and a source of truth. They differ
// only in risk vocabulary: "refund" and "production" are high-risk markers, the
// acknowledgement wording carries none. Their required tier sets must be equal.
func TestRequiredTiersDoNotVaryWithRiskKeywords(t *testing.T) {
	synthesis := TaskSynthesis{
		Intent:          "financial_action",
		Complexity:      "complex",
		PlannedAction:   "execute_directly",
		RetrievalNeeded: true,
	}
	risky := BuildPerception("Process the refund for order 42 in production.", synthesis)
	neutral := BuildPerception("Process the order 42 acknowledgement.", synthesis)

	if risky.SourceOfTruth != neutral.SourceOfTruth {
		t.Fatalf("the two prompts must share a source of truth for this test to bind; got %q and %q", risky.SourceOfTruth, neutral.SourceOfTruth)
	}
	if !sameTierSet(risky.RequiredMemoryTiers, neutral.RequiredMemoryTiers) {
		t.Errorf("risk vocabulary changed the required tier set: risky=%+v neutral=%+v", risky.RequiredMemoryTiers, neutral.RequiredMemoryTiers)
	}
}

func sameTierSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]int, len(a))
	for _, tier := range a {
		seen[tier]++
	}
	for _, tier := range b {
		seen[tier]--
	}
	for _, count := range seen {
		if count != 0 {
			return false
		}
	}
	return true
}

// TestDelegationFloorAndHeadAreIndependent pins the floor-plus-extend shape that
// KOP-428 gives the delegation route (requiresSubagentDelegationTurn).
//
// Two independent properties, and the test fails if either one starts depending on
// the other:
//
//  1. The lexical floor decides on its own. An explicit "subagent" turn reaches the
//     delegation surface with an UNCLASSIFIED TurnClassification, which is what a
//     missing embedder or a failed embed produces. The head is not allowed to become
//     a precondition, because an embedder outage would then silently strip the
//     orchestration tools from the one class that cannot route any other way.
//  2. The head extends the floor. A paraphrase that uses none of the floor's words
//     reaches the same surface only when the head fires, and not otherwise.
//
// The head is deliberately precision-biased, so most paraphrases do NOT fire. That is
// measured by TestTurnDelegationCalibrationSoak. This test uses a fixed classification
// so it states the WIRING, not the threshold.
func TestDelegationFloorAndHeadAreIndependent(t *testing.T) {
	synthesis := TaskSynthesis{Intent: "task", Complexity: "moderate", PlannedAction: "execute_directly"}

	explicit := "Delegate this research to a subagent from the roster."
	if !turntext.LooksLikeSubagentDelegationTask(strings.ToLower(explicit)) {
		t.Fatalf("test premise broken: %q must be matched by the lexical floor", explicit)
	}
	unclassified := classify.TurnClassification{} // no embedder, or an embed failure
	policy := DeriveTurnEnvelopePolicyClassified(explicit, synthesis, BuildPerception(explicit, synthesis), 1, unclassified)
	if policy.ToolProfile != ToolProfileFocusedDelegation {
		t.Errorf("the floor must select the delegation surface without the head; got profile %q. An embedder outage would strip the orchestration tools from the explicit class", policy.ToolProfile)
	}

	paraphrase := "Break this into parts and give each part to a separate helper."
	if turntext.LooksLikeSubagentDelegationTask(strings.ToLower(paraphrase)) {
		t.Fatalf("test premise broken: %q must be a lexical-floor miss", paraphrase)
	}
	quiet := classify.TurnClassification{Classified: true, DelegationMargin: classify.TurnDelegationThreshold - 0.01}
	if p := DeriveTurnEnvelopePolicyClassified(paraphrase, synthesis, BuildPerception(paraphrase, synthesis), 1, quiet); p.ToolProfile == ToolProfileFocusedDelegation {
		t.Errorf("a floor miss below the cut must not reach the delegation surface: the profile is exclusive and would strip web, file and authoring tools")
	}
	firing := classify.TurnClassification{Classified: true, DelegationMargin: classify.TurnDelegationThreshold + 0.01}
	if p := DeriveTurnEnvelopePolicyClassified(paraphrase, synthesis, BuildPerception(paraphrase, synthesis), 1, firing); p.ToolProfile != ToolProfileFocusedDelegation {
		t.Errorf("a firing head must extend the surface to a floor miss; got profile %q", p.ToolProfile)
	}
}

// TestContinuityFloorAndHeadAreIndependent pins the floor-plus-extend shape that
// KOP-428 P3 gives the retrieval decision.
//
// Four properties, and the test fails if any one starts to depend on another:
//
//  1. The lexical floor decides on its own. A turn that names the prior thread
//     ("we discussed earlier") retrieves with an UNCLASSIFIED TurnClassification,
//     which is what a missing embedder or a failed embed produces. The head is never
//     a precondition, so an embedder outage keeps today's behaviour exactly.
//  2. The head extends the floor. An elliptical continuation that uses none of the
//     floor's words retrieves only when the head fires.
//  3. The head never vetoes. It cannot turn a floor YES into a NO.
//  4. The head is silent on turn 1. There is no prior thread to retrieve, and the
//     head reads text only, so it cannot know that.
//
// The elliptical turn is chosen so that the head is the DECIDING layer. Most longer
// elliptical turns already retrieve through applied_learning_uncertainty, where the
// head would only change the reason string and the test would pass for the wrong
// reason. "try the other one" is short enough to score no procedural uncertainty.
//
// This test uses fixed classifications, so it states the WIRING, not the threshold.
// TestTurnContinuityCalibrationSoak measures the threshold.
func TestContinuityFloorAndHeadAreIndependent(t *testing.T) {
	const explicit = "Update the note we discussed earlier with today's decisions."
	if !taskNeedsPriorContext(strings.ToLower(explicit)) {
		t.Fatalf("test premise broken: %q must be matched by the lexical floor", explicit)
	}
	const elliptical = "try the other one"
	lower := strings.ToLower(elliptical)
	if taskNeedsPriorContext(lower) || taskNeedsEvidence(lower) || turnCarriesContinuityCue(lower) {
		t.Fatalf("test premise broken: %q must be a lexical-floor miss", elliptical)
	}

	// An elliptical imperative leans ACTION, so the turn reaches the task arm of
	// shouldRetrieveForTurn. Without this the intent classifier reads it as a
	// question, and the question arm retrieves before the head is consulted.
	action := classify.TurnIntentActionThreshold + 0.01
	unclassified := classify.TurnClassification{} // no embedder, or an embed failure
	quiet := classify.TurnClassification{Classified: true, IntentActionMargin: action, ContinuityMargin: classify.TurnContinuityThreshold - 0.01}
	firing := classify.TurnClassification{Classified: true, IntentActionMargin: action, ContinuityMargin: classify.TurnContinuityThreshold + 0.01}

	// 1. Floor alone.
	if got := SynthesizeTaskStateClassified(explicit, 2, nil, unclassified); !got.RetrievalNeeded {
		t.Errorf("the floor must decide retrieval without the head; reason=%q. An embedder outage would otherwise strip prior context from the turns that name it", got.RetrievalReason)
	}
	// 3. The head never vetoes the floor.
	if got := SynthesizeTaskStateClassified(explicit, 2, nil, quiet); !got.RetrievalNeeded {
		t.Errorf("a quiet head must not veto the floor; reason=%q", got.RetrievalReason)
	}

	// 2. The head extends the floor, and only when it fires.
	if got := SynthesizeTaskStateClassified(elliptical, 2, nil, quiet); got.RetrievalNeeded {
		t.Errorf("a floor miss below the cut must not retrieve; reason=%q. A false positive here is the v1.4.1 false capability denial", got.RetrievalReason)
	}
	got := SynthesizeTaskStateClassified(elliptical, 2, nil, firing)
	if !got.RetrievalNeeded {
		t.Errorf("a firing head must extend retrieval to a floor miss; reason=%q", got.RetrievalReason)
	}
	if got.RetrievalReason != "semantic_continuity" {
		t.Errorf("retrieval reason = %q, want semantic_continuity: the two layers must stay separable in the trace", got.RetrievalReason)
	}

	// 4. Silent on turn 1.
	if got := SynthesizeTaskStateClassified(elliptical, 1, nil, firing); got.RetrievalNeeded {
		t.Errorf("the head must not fire on turn 1; reason=%q. There is no prior thread to retrieve", got.RetrievalReason)
	}
}

// TestMemoryActionFloorAndHeadAreIndependent pins the floor-plus-extend shape that
// KOP-428 P3 gives the memory-backed-action route, and the misroute it repairs.
//
// Four properties:
//
//  1. The lexical floor decides on its own. "Review your memories and take a
//     proactive action" reaches the memory surface with an UNCLASSIFIED
//     TurnClassification, which is what a missing embedder or a failed embed
//     produces. An embedder outage keeps today's behaviour exactly.
//  2. The head extends the floor, and only when it fires.
//  3. The head never vetoes. It cannot turn a floor YES into a NO.
//  4. The firing head PRE-EMPTS the inspection misroute. This is the measured defect:
//     "look through what you have saved about me and act on it" leans INSPECTION
//     (+0.0040 to +0.0373 on the four measured turns) while the lexical inspection
//     floor stays quiet, so the turn lands on a focused-inspection envelope with
//     AllowRetrieval false and a six-tool filesystem surface. The agent can then
//     neither read memory nor retrieve. The memory branch runs ahead of the adaptive
//     inspection tier in focusedTurnPolicy, so extending requiresMemoryBackedAction
//     alone repairs both symptoms.
//
// This test uses fixed classifications, so it states the WIRING, not the threshold.
// TestTurnMemoryActionCalibrationSoak measures the threshold.
func TestMemoryActionFloorAndHeadAreIndependent(t *testing.T) {
	synthesis := TaskSynthesis{Intent: "task", Complexity: "moderate", PlannedAction: "execute_directly"}

	const explicit = "Review your memories and take a proactive action."
	if !turntext.LooksLikeMemoryBackedActionTask(strings.ToLower(explicit)) {
		t.Fatalf("test premise broken: %q must be matched by the lexical floor", explicit)
	}
	const paraphrase = "Look through what you have saved about me and act on it."
	if turntext.LooksLikeMemoryBackedActionTask(strings.ToLower(paraphrase)) {
		t.Fatalf("test premise broken: %q must be a lexical-floor miss", paraphrase)
	}

	unclassified := classify.TurnClassification{} // no embedder, or an embed failure
	quiet := classify.TurnClassification{Classified: true, MemoryActionMargin: classify.TurnMemoryActionThreshold - 0.01}
	firing := classify.TurnClassification{Classified: true, MemoryActionMargin: classify.TurnMemoryActionThreshold + 0.01}

	// 1. Floor alone.
	p := DeriveTurnEnvelopePolicyClassified(explicit, synthesis, BuildPerception(explicit, synthesis), 2, unclassified)
	if p.ToolProfile != ToolProfileFocusedMemoryAction {
		t.Errorf("the floor must select the memory surface without the head; got profile %q. An embedder outage would otherwise strip the memory tools from the explicit class", p.ToolProfile)
	}
	// 3. The head never vetoes the floor.
	p = DeriveTurnEnvelopePolicyClassified(explicit, synthesis, BuildPerception(explicit, synthesis), 2, quiet)
	if p.ToolProfile != ToolProfileFocusedMemoryAction {
		t.Errorf("a quiet head must not veto the floor; got profile %q", p.ToolProfile)
	}

	// 2. The head extends the floor, and only when it fires.
	p = DeriveTurnEnvelopePolicyClassified(paraphrase, synthesis, BuildPerception(paraphrase, synthesis), 2, quiet)
	if p.ToolProfile == ToolProfileFocusedMemoryAction {
		t.Errorf("a floor miss below the cut must not reach the memory surface: the profile admits no write tool")
	}
	p = DeriveTurnEnvelopePolicyClassified(paraphrase, synthesis, BuildPerception(paraphrase, synthesis), 2, firing)
	if p.ToolProfile != ToolProfileFocusedMemoryAction {
		t.Errorf("a firing head must extend the surface to a floor miss; got profile %q", p.ToolProfile)
	}

	// 4. The firing head pre-empts the inspection misroute.
	leansInspection := classify.TurnClassification{
		Classified:         true,
		InspectionMargin:   classify.TurnInspectionThreshold + 0.01,
		MemoryActionMargin: classify.TurnMemoryActionThreshold + 0.01,
	}
	p = DeriveTurnEnvelopePolicyClassified(paraphrase, synthesis, BuildPerception(paraphrase, synthesis), 2, leansInspection)
	if p.ToolProfile != ToolProfileFocusedMemoryAction {
		t.Errorf("the memory head must pre-empt the inspection head on a personal-memory turn; got profile %q. This is the measured misroute: a focused-inspection envelope offers a filesystem surface to a turn that needs memory", p.ToolProfile)
	}
	if !p.AllowRetrieval {
		t.Errorf("the memory route must keep retrieval on; the inspection route turns it off, which is the second half of the same defect")
	}
}
