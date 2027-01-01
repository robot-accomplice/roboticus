package turnpolicy

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
)

// WHY. Envelope sizes are the operator's policy ([turn_envelopes]); the decision table only picks
// the kind. A set size must reach the turn, an unset one must keep the old literal, and a widened
// envelope must keep the sizes the turn was derived with.
func TestDeriveTurnEnvelopePolicyClassified_ConfigSizesTheEnvelope(t *testing.T) {
	syn := tasksynth.TaskSynthesis{Intent: "task", Complexity: "complex"}
	derive := func(s core.TurnEnvelopesConfig, turns int, syn tasksynth.TaskSynthesis) TurnEnvelopePolicy {
		return DeriveTurnEnvelopePolicyClassified("refactor the parser", syn, perception.BuildPerception("refactor the parser", syn), turns, classify.TurnClassification{}, s)
	}
	if got := derive(core.TurnEnvelopesConfig{}, 5, syn).ContextBudget; got != core.DefaultTurnEnvelopes.Heavy.ContextBudget {
		t.Fatalf("unset heavy budget: want the default %d, got %d", core.DefaultTurnEnvelopes.Heavy.ContextBudget, got)
	}
	if got := derive(core.TurnEnvelopesConfig{Heavy: core.TurnEnvelope{ContextBudget: 12000}}, 5, syn).ContextBudget; got != 12000 {
		t.Fatalf("configured heavy budget: want 12000, got %d", got)
	}
	plain := tasksynth.TaskSynthesis{Intent: "question", Complexity: "moderate"}
	s := core.TurnEnvelopesConfig{EarlySessionTurns: 1, StandardEarly: core.TurnEnvelope{ContextBudget: 1000}, Standard: core.TurnEnvelope{ContextBudget: 5000}}
	a, b := derive(s, 1, plain), derive(s, 2, plain)
	if a.Reason != "default adaptive envelope for normal turns" {
		t.Fatalf("precondition: want the default adaptive branch, got %q", a.Reason)
	}
	if a.ContextBudget != 1000 || b.ContextBudget != 5000 {
		t.Fatalf("early_session_turns=1: want 1000 then 5000, got %d then %d", a.ContextBudget, b.ContextBudget)
	}
	light := TurnEnvelopePolicy{Weight: TurnWeightLight, sizes: &core.TurnEnvelopesConfig{Widened: core.TurnEnvelope{ContextBudget: 7000}}}
	if got := light.Expanded().ContextBudget; got != 7000 {
		t.Fatalf("widened envelope: want the derived size 7000, got %d", got)
	}
}
