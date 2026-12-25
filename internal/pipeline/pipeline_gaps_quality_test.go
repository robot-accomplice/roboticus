package pipeline

import "testing"

func TestEvaluateOutputQuality_UsesStructuralChecksNotEnglishWordLists(t *testing.T) {
	// Substantive answers mentioning "TODO" or "placeholder" or opening with
	// polite English phrases must not be falsely rejected (KOP-24).
	todoSummary := "Of course — found 3 TODO comments and 2 placeholder inputs across auth.go and settings.js:\n- auth.go:42 TODO refresh token\n- settings.js:18 placeholder label"
	if res := evaluateOutputQuality(todoSummary, "List TODO items"); res.Verdict != QualityPass {
		t.Fatalf("substantive TODO summary falsely rejected: %+v", res)
	}

	// Empty or <20-char responses still trigger retry.
	if res := evaluateOutputQuality("ok", "List TODO items"); res.Verdict != QualityRetry {
		t.Fatalf("too-short output should retry, got %+v", res)
	}

	// Disproportionately brief output for a complex task still triggers retry.
	complexTask := "Audit the authentication subsystem, document every token refresh path, compare against the session expiry rules, and list all concrete defects."
	if res := evaluateOutputQuality("Everything looks fine overall.", complexTask); res.Verdict != QualityRetry {
		t.Fatalf("disproportionately brief answer for complex task should retry, got %+v", res)
	}
}
