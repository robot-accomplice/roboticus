package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/trace"
)

func TestStageAuthority_AttachesResolvedSecurityClaimToSessionAndTrace(t *testing.T) {
	pipe := New(PipelineDeps{})
	pc := &pipelineContext{
		cfg: PresetChannel("telegram"),
		input: Input{
			Claim: &ChannelClaimContext{
				SenderID:            "sender-1",
				ChatID:              "chat-1",
				Platform:            "telegram",
				SenderInAllowlist:   true,
				AllowlistConfigured: true,
				TrustedSenderIDs:    []string{"chat-1"},
			},
		},
		session: NewSession("s1", "agent-1", "TestBot"),
		tr:      trace.NewTraceRecorder(),
	}

	pipe.stageAuthority(context.Background(), pc)

	if pc.session.SecurityClaim == nil {
		t.Fatal("expected security claim on session")
	}
	if got := pc.session.SecurityClaim.Authority; got != core.AuthorityOperator {
		t.Fatalf("authority = %s, want %s", got, core.AuthorityOperator)
	}
	if got := pc.session.SecurityClaim.Channel; got != "telegram" {
		t.Fatalf("channel = %q, want telegram", got)
	}
	if got := pc.session.SecurityClaim.SenderID; got != "sender-1" {
		t.Fatalf("sender id = %q, want sender-1", got)
	}
	if pc.session.Authority != core.AuthorityOperator {
		t.Fatalf("session authority = %s, want %s", pc.session.Authority, core.AuthorityOperator)
	}

	pt := pc.tr.Finish("turn-1", "channel")
	authSpanFound := false
	for _, span := range pt.Stages {
		if span.Name != "authority_resolution" {
			continue
		}
		authSpanFound = true
		if got := span.Metadata["authority"]; got != core.AuthorityOperator.String() {
			t.Fatalf("trace authority annotation = %v, want %s", got, core.AuthorityOperator)
		}
		rawSources, _ := span.Metadata["claim_sources"].(string)
		if !strings.Contains(rawSources, core.ClaimSourceChannelAllowList.String()) {
			t.Fatalf("trace claim_sources missing allow-list source: %q", rawSources)
		}
		if !strings.Contains(rawSources, core.ClaimSourceTrustedSenderID.String()) {
			t.Fatalf("trace claim_sources missing trusted-sender source: %q", rawSources)
		}
	}
	if !authSpanFound {
		t.Fatal("expected authority_resolution span")
	}
}

func TestStageAuthority_ThreatCautionDowngradesOperatorClaim(t *testing.T) {
	pipe := New(PipelineDeps{})
	pc := &pipelineContext{
		cfg:           PresetAPI(),
		input:         Input{},
		session:       NewSession("s1", "agent-1", "TestBot"),
		tr:            trace.NewTraceRecorder(),
		threatCaution: true,
	}

	pipe.stageAuthority(context.Background(), pc)

	if pc.session.SecurityClaim == nil {
		t.Fatal("expected security claim on session")
	}
	// Injection caution caps authority at the configured ThreatCautionCeiling (default
	// External, threat_ceiling.go) for ALL resolution paths — not a one-level Operator->
	// Peer nudge. An operator-level claim under caution drops to External, the safe floor,
	// matching the config path (and closing the RBAC-bypass gap).
	if got := pc.session.SecurityClaim.Authority; got != core.AuthorityExternal {
		t.Fatalf("authority = %s, want %s", got, core.AuthorityExternal)
	}
	if !pc.session.SecurityClaim.ThreatDowngraded {
		t.Fatal("expected threat downgrade marker on security claim")
	}
	if pc.session.Authority != core.AuthorityExternal {
		t.Fatalf("session authority = %s, want %s", pc.session.Authority, core.AuthorityExternal)
	}
}

// The threat-caution cap must apply to the RBAC PRE-RESOLVED authority path too, not
// just the config path — a caution-flagged turn from an RBAC-bound operator cannot keep
// operator authority. stageAuthority.applyThreatCautionCeiling is the single, path-
// agnostic enforcement point; this locks it for the fast path (config.go documents that
// the fast path deliberately does NOT re-apply the ceiling because the stage does).
func TestStageAuthority_ThreatCautionCapsRBACPreResolvedOperator(t *testing.T) {
	op := core.AuthorityOperator
	pipe := New(PipelineDeps{})
	pc := &pipelineContext{
		cfg: PresetChannel("telegram"),
		input: Input{Claim: &ChannelClaimContext{
			SenderID:             "rbac-op",
			Platform:             "telegram",
			PreResolvedPrincipal: &core.PrincipalResolution{Authority: op}, // authority came from an RBAC binding, bypassing config grants
		}},
		session:       NewSession("s1", "agent-1", "TestBot"),
		tr:            trace.NewTraceRecorder(),
		threatCaution: true,
	}

	pipe.stageAuthority(context.Background(), pc)

	// Without caution the RBAC operator would resolve to Operator; caution caps it at the
	// configured ceiling (default External) — identical to the config path.
	if got := pc.session.SecurityClaim.Authority; got != core.AuthorityExternal {
		t.Fatalf("RBAC pre-resolved authority under caution = %s, want %s", got, core.AuthorityExternal)
	}
	if !pc.session.SecurityClaim.ThreatDowngraded {
		t.Fatal("expected threat downgrade marker on the RBAC-path claim")
	}
	// The claim still records that authority came from the RBAC binding.
	var fromRBAC bool
	for _, s := range pc.session.SecurityClaim.Sources {
		if s == core.ClaimSourceRBAC {
			fromRBAC = true
		}
	}
	if !fromRBAC {
		t.Fatalf("claim sources must include RBAC, got %v", pc.session.SecurityClaim.Sources)
	}
}
