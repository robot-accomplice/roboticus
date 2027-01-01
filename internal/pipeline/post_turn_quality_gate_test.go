package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/posturn"
	"roboticus/internal/pipeline/trace"
)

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
	if unsafe, _ := posturn.TurnUnsafeToIngest(pc.session, "The capital of France is Paris."); !unsafe {
		t.Fatal("memory gate must refuse to ingest an RBAC-path injection-caution turn (coupling regression)")
	}
}
