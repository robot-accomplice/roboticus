package llm

import "testing"

func TestEstimateOutputTokens(t *testing.T) {
	if got := EstimateOutputTokens(""); got != 0 {
		t.Errorf("empty = %d, want 0", got)
	}
	if got := EstimateOutputTokens("   "); got != 0 {
		t.Errorf("whitespace = %d, want 0", got)
	}
	if got := EstimateOutputTokens("hi"); got != 1 {
		t.Errorf("short text must floor to 1 token, got %d", got)
	}
	// ~40 runes / 4 = 10.
	if got := EstimateOutputTokens("0123456789012345678901234567890123456789"); got != 10 {
		t.Errorf("40 runes = %d tokens, want 10", got)
	}
}

func TestEffectiveTokensPerSecond(t *testing.T) {
	// 40 runes -> 10 tokens, over 2000ms -> 5 tok/s.
	if got := EffectiveTokensPerSecond("0123456789012345678901234567890123456789", 2000); got != 5 {
		t.Errorf("tok/s = %v, want 5", got)
	}
	// No measurable latency or no output -> 0 (never divide by zero).
	if got := EffectiveTokensPerSecond("some text", 0); got != 0 {
		t.Errorf("zero latency must yield 0, got %v", got)
	}
	if got := EffectiveTokensPerSecond("", 1000); got != 0 {
		t.Errorf("no output must yield 0, got %v", got)
	}
	if got := EffectiveTokensPerSecond("x", -5); got != 0 {
		t.Errorf("negative latency must yield 0, got %v", got)
	}
}
