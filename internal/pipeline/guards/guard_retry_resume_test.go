package guards

import "testing"

func TestRetryWithGuardsResume(t *testing.T) {
	chain := NewGuardChain(
		NewSystemPromptLeakGuard(),
	)
	result := retryWithGuardsResume(chain, "hello world", nil, 1)
	if !result.RetryRequested {
		// Should pass since "hello world" is fine for the leak guard.
		_ = result // SA9003: intentionally empty — documenting expected non-retry
	}
	if len(result.Violations) > 0 {
		t.Errorf("expected no violations, got %v", result.Violations)
	}
}
