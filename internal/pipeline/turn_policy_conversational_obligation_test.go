package pipeline

import (
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/turnpolicy"
)

// A turn the framework itself classified as CONVERSATIONAL must not be given an action-proof
// obligation it can never discharge.
//
// RECORDED (local-sidecar soak 2026-08-12, turn 657cdfe6398755850054738e48e7a74f). The prompt was
// "Greet me briefly." Semantic tool selection put the cron tool on the surface, which set
// ToolProfileFocusedScheduling, which added OperationScheduling as a proof obligation. The reflect
// phase then refused to let the turn finish:
//
//	required_operation: "scheduling", selected_tool_names: ["cron"],
//	"this turn requires scheduling proof and still lacks it; call a selected scheduling tool or
//	 report the concrete tool, policy, provider, or capability blocker"
//
// The model kept greeting, no scheduling proof could exist, the loop churn-terminated with
// same_route_no_progress, and the operator received "I wasn't able to produce an answer".
//
// The turn's OWN synthesis contradicted the obligation at the moment it was imposed:
// intent "conversational", planned_action "execute_directly", retrieval_needed false. A tool
// appearing on the surface is a RETRIEVAL artifact; it is not evidence that the user asked for that
// operation, and it must not outrank the classification of what the user actually asked for.
func TestRequiredActionEvidence_ConversationalTurnIsNotObligedToProveAnOperation(t *testing.T) {
	// The recorded case: cron selected for a greeting.
	policy := turnpolicy.TurnEnvelopePolicy{ToolProfile: turnpolicy.ToolProfileFocusedScheduling}
	synthesis := tasksynth.TaskSynthesis{Intent: "conversational", PlannedAction: "execute_directly"}

	if got := requiredActionEvidenceForTurn(policy, synthesis); len(got) != 0 {
		t.Fatalf("a conversational turn was obliged to prove %v; it can never discharge that, and the "+
			"turn ends with no answer at all", got)
	}
}

// Every other profile that can force an obligation is covered, because the defect is the OBLIGATION
// being imposed on a conversational turn, not scheduling specifically. A greeting that happens to
// retrieve a write tool must not be obliged to write either.
func TestRequiredActionEvidence_NoProfileObligesAConversationalTurn(t *testing.T) {
	synthesis := tasksynth.TaskSynthesis{Intent: "conversational", PlannedAction: "execute_directly"}
	for name, policy := range map[string]turnpolicy.TurnEnvelopePolicy{
		"artifact write": {RequireArtifactWrite: true},
		"delegation":     {RequireDelegation: true},
		"web read":       {ToolProfile: turnpolicy.ToolProfileFocusedWebRead},
		"memory action":  {ToolProfile: turnpolicy.ToolProfileFocusedMemoryAction},
		"scheduling":     {ToolProfile: turnpolicy.ToolProfileFocusedScheduling},
	} {
		if got := requiredActionEvidenceForTurn(policy, synthesis); len(got) != 0 {
			t.Errorf("%s: conversational turn obliged to prove %v", name, got)
		}
	}
}

// The obligations must SURVIVE for the turns they exist for. They were added because a turn that
// genuinely asks for delegation or an artifact write is otherwise never steered to the tool and
// narrates it instead (recorded 2026-06-22). Narrowing the rule to conversational turns must not
// weaken that.
func TestRequiredActionEvidence_ActionTurnsKeepTheirObligation(t *testing.T) {
	cases := []struct {
		name   string
		policy turnpolicy.TurnEnvelopePolicy
		want   string
	}{
		{"scheduling", turnpolicy.TurnEnvelopePolicy{ToolProfile: turnpolicy.ToolProfileFocusedScheduling}, string(agenttools.OperationScheduling)},
		{"artifact write", turnpolicy.TurnEnvelopePolicy{RequireArtifactWrite: true}, string(agenttools.OperationArtifactWrite)},
		{"delegation", turnpolicy.TurnEnvelopePolicy{RequireDelegation: true}, string(agenttools.OperationDelegation)},
		{"web read", turnpolicy.TurnEnvelopePolicy{ToolProfile: turnpolicy.ToolProfileFocusedWebRead}, string(agenttools.OperationWebRead)},
		{"memory action", turnpolicy.TurnEnvelopePolicy{ToolProfile: turnpolicy.ToolProfileFocusedMemoryAction}, string(agenttools.OperationMemoryRead)},
	}
	// A turn that ASKS for the action: not conversational, so the obligation stands.
	synthesis := tasksynth.TaskSynthesis{Intent: "task", PlannedAction: "execute_directly"}
	for _, tc := range cases {
		got := requiredActionEvidenceForTurn(tc.policy, synthesis)
		if !hasEvidence(got, tc.want) {
			t.Errorf("%s: obligation lost, got %v want %q", tc.name, got, tc.want)
		}
	}
}

// A DELEGATING turn is not conversational whatever its intent label says: planned_action is the
// stronger signal there, and dropping a delegation obligation would re-open the recorded defect
// where an explicit "have a subagent do X" turn never delegated.
func TestRequiredActionEvidence_DelegationSurvivesAConversationalIntentLabel(t *testing.T) {
	policy := turnpolicy.TurnEnvelopePolicy{RequireDelegation: true}
	synthesis := tasksynth.TaskSynthesis{Intent: "conversational", PlannedAction: "delegate_to_specialist"}

	if got := requiredActionEvidenceForTurn(policy, synthesis); !hasEvidence(got, string(agenttools.OperationDelegation)) {
		t.Fatalf("a delegating turn lost its delegation obligation on an intent label, got %v", got)
	}
}

// An UNCLASSIFIED turn keeps its obligation. The rule narrows on a POSITIVE classification of
// "conversational"; absent synthesis must not become a way to shed obligations.
func TestRequiredActionEvidence_UnclassifiedTurnKeepsItsObligation(t *testing.T) {
	policy := turnpolicy.TurnEnvelopePolicy{ToolProfile: turnpolicy.ToolProfileFocusedScheduling}

	if got := requiredActionEvidenceForTurn(policy, tasksynth.TaskSynthesis{}); !hasEvidence(got, string(agenttools.OperationScheduling)) {
		t.Fatalf("an unclassified turn shed its obligation, got %v", got)
	}
}
