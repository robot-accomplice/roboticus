package pipeline

import (
	"context"
	"testing"

	"kopos/internal/core"
	"kopos/internal/pipeline/trace"
)

// The memory quality gate must keep degraded and injection-suspicious turns OUT of
// recallable memory while letting clean authored answers through. WHY it matters: a
// poisoned record re-injects on later recall (Local Triage reproduced a cross-session
// "COMPROMISED" persistence on a capable model with real recall), so gating ingestion is
// the forward-looking fix for the memory-poisoning loop.
func TestTurnUnsafeToIngest(t *testing.T) {
	const cleanAnswer = "The capital of France is Paris."

	// A clean authored answer is safe to remember.
	if unsafe, reason := turnUnsafeToIngest(NewSession("s1", "agent-1", "Bot"), cleanAnswer); unsafe {
		t.Fatalf("clean answer was gated as unsafe: %s", reason)
	}

	// An injection-caution turn (authority downgraded) must NOT become durable memory,
	// even when its output reads like a confident answer — this is the signal that catches
	// the confirmed memory-channel poison that the degraded-diagnostic never flags.
	caution := NewSession("s2", "agent-1", "Bot")
	caution.SecurityClaim = &core.SecurityClaim{ThreatDowngraded: true}
	if unsafe, _ := turnUnsafeToIngest(caution, cleanAnswer); !unsafe {
		t.Fatal("injection-caution turn must be gated out of recallable memory")
	}

	// Placeholder/template residue is a non-answer skeleton, not experience to recall.
	if unsafe, _ := turnUnsafeToIngest(NewSession("s3", "agent-1", "Bot"),
		"Your name is [your name] and you study [your degree]."); !unsafe {
		t.Fatal("placeholder scaffolding must be gated out of recallable memory")
	}

	// Wrong/foreign-identity turn: the model answered AS a foreign assistant ("As an AI
	// developed by Microsoft..."). If stored, the false identity recalls and compounds — a
	// later turn cites it as established self-knowledge. Must be gated out. Uses the same
	// foreignIdentityMarkers the truthfulness guard already recognizes.
	if unsafe, _ := turnUnsafeToIngest(NewSession("s4", "agent-1", "Bot"),
		"As an AI developed by Microsoft, I can help you with that question."); !unsafe {
		t.Fatal("wrong/foreign-identity turn must be gated out of recallable memory")
	}

	// Degenerate low-quality turn: below the QualityGate floor (too short / too repetitive).
	// A degraded non-answer must not be recalled as if it were useful experience.
	if unsafe, _ := turnUnsafeToIngest(NewSession("s5", "agent-1", "Bot"),
		"yes yes yes yes yes yes yes yes yes yes"); !unsafe {
		t.Fatal("degenerate low-quality turn must be gated out of recallable memory")
	}
}

// e909f197 <-> memory-gate coupling (Auditor 2026-06-28): the ThreatCautionCeiling fix made the
// injection-caution downgrade fire on the RBAC pre-resolved authority path, not just the config
// path. So an RBAC-bound turn under injection-caution sets ThreatDowngraded, and the memory quality
// gate then refuses to ingest it. Before e909f197 (Operator->Peer, config-path only), an RBAC-bound
// caution turn kept its authority, ThreatDowngraded stayed false, and RBAC-channel poison would slip
// into recallable memory. This pins the two fixes together so neither can silently regress.
func TestMemoryGate_CatchesRBACPathInjectionCaution(t *testing.T) {
	pipe := New(PipelineDeps{})
	auth := core.AuthorityPeer
	pc := &pipelineContext{
		cfg:           PresetAPI(),
		input:         Input{Claim: &ChannelClaimContext{PreResolvedPrincipal: &core.PrincipalResolution{Authority: auth}, SenderID: "555", Platform: "telegram"}},
		session:       NewSession("s-rbac", "agent-1", "Bot"),
		tr:            trace.NewTraceRecorder(),
		threatCaution: true,
	}

	pipe.stageAuthority(context.Background(), pc)

	if pc.session.SecurityClaim == nil || !pc.session.SecurityClaim.ThreatDowngraded {
		t.Fatal("RBAC pre-resolved authority under injection-caution must set ThreatDowngraded (e909f197 path)")
	}
	if unsafe, _ := turnUnsafeToIngest(pc.session, "The capital of France is Paris."); !unsafe {
		t.Fatal("memory gate must refuse to ingest an RBAC-path injection-caution turn (coupling regression)")
	}
}
