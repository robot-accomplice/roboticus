package pipeline

import (
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/turnpolicy"
)

// A turn the PLANNER marked as delegation must require delegation evidence — the signal the
// delegation-phase shaping keys off of. Driven by synthesis.PlannedAction (the model's
// semantic decision), NOT a keyword match, so any phrasing the planner recognizes works and
// a capability/introspection query about subagents (planner: execute_directly) is not forced
// to delegate. Regression guard for the v1.3.0 finding that a delegation turn retained
// orchestration tools but never steered the model to invoke orchestrate-subagents.
func TestDelegationPlan_RequiresDelegationEvidence(t *testing.T) {
	prompt := "Please have a subagent create a brief global geopolitical situation report and save it to the workspace."

	delegated := turnpolicy.DeriveTurnEnvelopePolicy(prompt, tasksynth.TaskSynthesis{Intent: "task", PlannedAction: "delegate_to_specialist"}, 0)
	if delegated.ToolProfile != turnpolicy.ToolProfileFocusedDelegation {
		t.Fatalf("planner-delegation turn should resolve to focused_delegation, got %v", delegated.ToolProfile)
	}
	if !hasEvidence(requiredActionEvidenceForTurnPolicy(delegated), string(agenttools.OperationDelegation)) {
		t.Fatalf("planner-delegation turn must require OperationDelegation evidence, got %v", requiredActionEvidenceForTurnPolicy(delegated))
	}

	// A subagent QUERY (planner: execute_directly) shares the profile but must NOT be forced
	// to delegate.
	query := turnpolicy.DeriveTurnEnvelopePolicy("what can your subagents do?", tasksynth.TaskSynthesis{Intent: "question", PlannedAction: "execute_directly"}, 0)
	if hasEvidence(requiredActionEvidenceForTurnPolicy(query), string(agenttools.OperationDelegation)) {
		t.Fatalf("a subagent capability query must not require delegation evidence, got %v", requiredActionEvidenceForTurnPolicy(query))
	}
}

func hasEvidence(evidence []string, want string) bool {
	for _, e := range evidence {
		if e == want {
			return true
		}
	}
	return false
}
