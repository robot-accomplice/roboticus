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

func TestReservedOutputTokens(t *testing.T) {
	if got := ReservedOutputTokens(0); got != 0 {
		t.Fatalf("unknown window must reserve 0, got %d", got)
	}
	// 16384: reasoning=2048 + answer=512 + margin=256 = 2816.
	if got, want := ReservedOutputTokens(16384), 2048+MinCompletionBudget+CompletionSafetyMargin; got != want {
		t.Fatalf("ReservedOutputTokens(16384) = %d, want %d", got, want)
	}
	// 4096: reasoning=512 + answer=512 + margin=256 = 1280.
	if got, want := ReservedOutputTokens(4096), MinCompletionBudget+MinCompletionBudget+CompletionSafetyMargin; got != want {
		t.Fatalf("ReservedOutputTokens(4096) = %d, want %d", got, want)
	}
	// Tiny window clamps to half the window so input ceiling remains positive.
	if got := ReservedOutputTokens(1024); got != 512 {
		t.Fatalf("ReservedOutputTokens(1024) = %d, want 512", got)
	}
}
