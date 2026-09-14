package llm

import "testing"

// TestCompletionBudgetForWindow covers the shared response-space formula that feeds the
// generation-length shaping hint: window - input - margin, floored to MinCompletionBudget, and
// 0 (no hint) when the window is unknown.
func TestCompletionBudgetForWindow(t *testing.T) {
	if got := CompletionBudgetForWindow(0, 100); got != 0 {
		t.Fatalf("unknown window must yield 0 (no hint), got %d", got)
	}
	if got, want := CompletionBudgetForWindow(16384, 4000), 16384-4000-CompletionSafetyMargin; got != want {
		t.Fatalf("headroom = %d, want %d (window-input-margin)", got, want)
	}
	// Input near the window floors to MinCompletionBudget rather than going zero/negative.
	if got := CompletionBudgetForWindow(4096, 4000); got != MinCompletionBudget {
		t.Fatalf("tight window must floor to MinCompletionBudget (%d), got %d", MinCompletionBudget, got)
	}
}
