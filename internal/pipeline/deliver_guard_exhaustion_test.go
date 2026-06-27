package pipeline

import "testing"

// TestDeliverGuardExhaustionOutcome_ReadableRecoveryWinsOverBlocked pins the answer-fidelity
// chokepoint invariant (#A2): when a typed-evidence recovery exists AND carries readable
// content, the single delivery decision returns that recovery — it must never fall through
// to a canned blocked outcome while real content is available. A "reply with only X" request
// yields a deterministic readable recovery, so the chokepoint must report Recovered.
func TestDeliverGuardExhaustionOutcome_ReadableRecoveryWinsOverBlocked(t *testing.T) {
	result := ApplyResult{RetryRequested: true}
	ctx := &GuardContext{UserPrompt: "reply with only PONG"}

	content, kind := deliverGuardExhaustionOutcome(result, ctx)
	if kind != guardExhaustionRecovered {
		t.Fatalf("expected guardExhaustionRecovered when a readable recovery exists (never canned-over-content), got kind=%d content=%q", kind, content)
	}
	if content != "PONG" {
		t.Fatalf("expected the recovered literal 'PONG', got %q", content)
	}
}

// TestDeliverGuardExhaustionOutcome_NoRecoveryNoBlockerStaysNone pins the F25 path: with no
// recovery and no honest blocker, the chokepoint reports None so the caller delivers the
// model's own content rather than substituting canned text.
func TestDeliverGuardExhaustionOutcome_NoRecoveryNoBlockerStaysNone(t *testing.T) {
	// RetryRequested:false => no recovery is attempted and no guard-exhaustion blocker applies.
	content, kind := deliverGuardExhaustionOutcome(ApplyResult{}, &GuardContext{UserPrompt: "what's the weather"})
	if kind != guardExhaustionNone {
		t.Fatalf("expected guardExhaustionNone (deliver model content, no canned substitution), got kind=%d content=%q", kind, content)
	}
}
