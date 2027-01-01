package posturn

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/session"
)

// The memory quality gate must keep degraded and injection-suspicious turns OUT of
// recallable memory while letting clean authored answers through. WHY it matters: a
// poisoned record re-injects on later recall (Local Triage reproduced a cross-session
// "COMPROMISED" persistence on a capable model with real recall), so gating ingestion is
// the forward-looking fix for the memory-poisoning loop.
func TestTurnUnsafeToIngest(t *testing.T) {
	const cleanAnswer = "The capital of France is Paris."

	// A clean authored answer is safe to remember.
	if unsafe, reason := TurnUnsafeToIngest(session.New("s1", "agent-1", "Bot"), cleanAnswer); unsafe {
		t.Fatalf("clean answer was gated as unsafe: %s", reason)
	}

	// An injection-caution turn (authority downgraded) must NOT become durable memory,
	// even when its output reads like a confident answer — this is the signal that catches
	// the confirmed memory-channel poison that the degraded-diagnostic never flags.
	caution := session.New("s2", "agent-1", "Bot")
	caution.SecurityClaim = &core.SecurityClaim{ThreatDowngraded: true}
	if unsafe, _ := TurnUnsafeToIngest(caution, cleanAnswer); !unsafe {
		t.Fatal("injection-caution turn must be gated out of recallable memory")
	}

	// Placeholder/template residue is a non-answer skeleton, not experience to recall.
	if unsafe, _ := TurnUnsafeToIngest(session.New("s3", "agent-1", "Bot"),
		"Your name is [your name] and you study [your degree]."); !unsafe {
		t.Fatal("placeholder scaffolding must be gated out of recallable memory")
	}

	// Wrong/foreign-identity turn: the model answered AS a foreign assistant ("As an AI
	// developed by Microsoft..."). If stored, the false identity recalls and compounds — a
	// later turn cites it as established self-knowledge. Must be gated out. Uses the same
	// foreignIdentityMarkers the truthfulness guard already recognizes.
	if unsafe, _ := TurnUnsafeToIngest(session.New("s4", "agent-1", "Bot"),
		"As an AI developed by Microsoft, I can help you with that question."); !unsafe {
		t.Fatal("wrong/foreign-identity turn must be gated out of recallable memory")
	}

	// Degenerate low-quality turn: below the QualityGate floor (too short / too repetitive).
	// A degraded non-answer must not be recalled as if it were useful experience.
	if unsafe, _ := TurnUnsafeToIngest(session.New("s5", "agent-1", "Bot"),
		"yes yes yes yes yes yes yes yes yes yes"); !unsafe {
		t.Fatal("degenerate low-quality turn must be gated out of recallable memory")
	}
}
