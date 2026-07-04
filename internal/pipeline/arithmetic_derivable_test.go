package pipeline

import "testing"

// The VERIFIER must treat simple arithmetic as derivable (no retrieved evidence required).
// verificationLooksSimpleArithmetic was pinned (via the routing matcher) to only "2 + 2", so
// "what is 5+5" was verified as if it needed grounding and FAILED a trivially-correct answer
// (Neufreund: 5+5 → verifier retry → 43s). Broaden the VERIFIER check only (the routing
// matcher stays narrow so it doesn't change memory prep).
func TestVerificationLooksSimpleArithmetic_Broadened(t *testing.T) {
	arithmetic := []string{
		"what is 5+5",
		"what is 2 + 2",
		"what's 10 - 4",
		"3*7",
		"what is 12 * 12?",
		"reply only with the number: 8 / 2",
	}
	for _, p := range arithmetic {
		if !verificationLooksSimpleArithmetic(p) {
			t.Errorf("expected %q to be recognized as simple arithmetic (derivable, no evidence)", p)
		}
	}
	notArithmetic := []string{
		"what is the capital of france",
		"summarize my last week of emails",
		"we have 5+3 open bugs and 2+1 blockers this sprint, what should i prioritize first and why",
		// ABORT integrity finding: a compound short prompt or a date substring must NOT qualify —
		// otherwise the ungrounded non-arithmetic clause skips the evidence gates.
		"what is 5+5 and also our current balance",
		"tell me 8*8 and the capital of france too",
		"how many users signed up on 2024-01-05",
	}
	for _, p := range notArithmetic {
		if verificationLooksSimpleArithmetic(p) {
			t.Errorf("expected %q to NOT be treated as trivial arithmetic", p)
		}
	}
}
