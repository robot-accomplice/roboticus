package tasksynth

import "testing"

// WHY. The turn memory budget is configuration (memory.turn_budget_tokens and its factors), not a
// literal: the strategy must hand out exactly what the operator set for each turn kind.
func TestDecideRetrievalStrategy_BudgetFollowsSettings(t *testing.T) {
	b := RetrievalBudget{Tokens: 3000, ComplexFactor: 3, LongConversationFactor: 0.25, LongConversationTurns: 4}
	if got := DecideRetrievalStrategy(TaskSynthesis{Intent: "question", RetrievalNeeded: true}, 2, b).Budget; got != 3000 {
		t.Fatalf("question: want the configured 3000 tokens, got %d", got)
	}
	if got := DecideRetrievalStrategy(TaskSynthesis{Intent: "question", Complexity: "complex", RetrievalNeeded: true}, 2, b).Budget; got != 9000 {
		t.Fatalf("complex question: want 3000 x 3, got %d", got)
	}
	if got := DecideRetrievalStrategy(TaskSynthesis{Intent: "chat", RetrievalNeeded: true}, 5, b).Budget; got != 750 {
		t.Fatalf("long conversation (5 > 4 turns): want 3000 x 0.25, got %d", got)
	}
}
