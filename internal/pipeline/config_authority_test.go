package pipeline

import (
	"testing"

	"roboticus/internal/core"
)

// TestResolveSecurityClaim_ConfigAuthorityGovernsCeiling is the decisive
// inert->live proof at the pipeline boundary: a ClaimSecurityConfig whose
// AllowlistAuthority is set to a NON-default level (Operator, vs the hardcoded
// default Peer) produces a resolved claim that REFLECTS the config. Before the
// wiring, ResolveSecurityClaim ignored config and always used
// DefaultClaimSecurityConfig().AllowlistAuthority == Peer, so this asserted
// Operator would have been RED.
func TestResolveSecurityClaim_ConfigAuthorityGovernsCeiling(t *testing.T) {
	sec := core.DefaultClaimSecurityConfig()
	sec.AllowlistAuthority = core.AuthorityOperator // default is Peer

	claim := &ChannelClaimContext{
		SenderID: "peer-1", ChatID: "peer-1", Platform: "telegram",
		SenderInAllowlist: true, AllowlistConfigured: true,
	}
	got := ResolveSecurityClaim(AuthorityChannel, claim, sec)
	if got.Authority != core.AuthorityOperator {
		t.Fatalf("config allowlist_authority=Operator should govern resolved authority; got %v", got.Authority)
	}
}

// TestPresetListen_PinsAmbientExternalAuthority proves the always-on microphone is
// an unauthenticated ambient surface: PresetListen resolves to External authority
// even for a claim that matches the operator identity, so an ambient wake-phrase
// command can never wield operator capability. The contrast with PresetChannel (the
// same operator claim resolves to Operator) is what makes the posture load-bearing:
// routing a mic turn through the channel preset instead would silently grant it
// operator authority.
func TestPresetListen_PinsAmbientExternalAuthority(t *testing.T) {
	sec := core.DefaultClaimSecurityConfig()
	operatorClaim := &ChannelClaimContext{
		SenderID: "owner", ChatID: "owner", Platform: "listen",
		OperatorSenderIDs: []string{"owner"},
	}

	listen := ResolveSecurityClaim(PresetListen("listen").AuthorityMode, operatorClaim, sec)
	if listen.Authority != core.AuthorityExternal {
		t.Fatalf("listen preset must pin External authority regardless of claim; got %v", listen.Authority)
	}
	if listen.Ceiling != core.AuthorityExternal {
		t.Fatalf("ambient surface ceiling must not permit escalation; got %v", listen.Ceiling)
	}
	if PresetListen("listen").SkillFirstEnabled {
		t.Fatalf("PresetListen must disable SkillFirstEnabled to keep voice prompts lean")
	}

	channel := ResolveSecurityClaim(PresetChannel("listen").AuthorityMode, operatorClaim, sec)
	if channel.Authority != core.AuthorityOperator {
		t.Fatalf("guard assumption: the channel preset would grant this operator claim Operator; got %v", channel.Authority)
	}
}

// TestResolveSecurityClaim_AmbientCeilingSurvivesPreResolvedPrincipal proves the ambient
// microphone pin is "independent of any claim": even when a claim carries a pre-resolved RBAC
// principal whose role authority is Operator, an AuthorityAmbient turn resolves to External
// authority AND an External ceiling that can never rise. This is the load-bearing invariant a
// resumed listen-origin approval relies on (see resumePresetFor). Before the fix the RBAC
// fast path ignored the mode entirely and returned Ceiling=Operator, so a mic turn carrying
// an RBAC principal would silently escalate to operator capability.
func TestResolveSecurityClaim_AmbientCeilingSurvivesPreResolvedPrincipal(t *testing.T) {
	claim := &ChannelClaimContext{
		SenderID: "owner", ChatID: "owner", Platform: "listen",
		OperatorSenderIDs:    []string{"owner"},
		PreResolvedPrincipal: &core.PrincipalResolution{Authority: core.AuthorityOperator},
	}
	got := ResolveSecurityClaim(AuthorityAmbient, claim, core.DefaultClaimSecurityConfig())
	if got.Authority != core.AuthorityExternal {
		t.Fatalf("ambient mode must pin External authority independent of any claim; got %v", got.Authority)
	}
	if got.Ceiling != core.AuthorityExternal {
		t.Fatalf("ambient ceiling must never rise even with a pre-resolved RBAC principal; got %v", got.Ceiling)
	}
}

// TestResolveSecurityClaim_DefaultPreservesBehavior proves that passing the
// default config preserves today's behavior: an allowlisted sender resolves to
// Peer (the capability-preserving requirement).
func TestResolveSecurityClaim_DefaultPreservesBehavior(t *testing.T) {
	claim := &ChannelClaimContext{
		SenderID: "peer-1", ChatID: "peer-1", Platform: "telegram",
		SenderInAllowlist: true, AllowlistConfigured: true,
	}
	got := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig())
	if got.Authority != core.AuthorityPeer {
		t.Fatalf("default config should preserve Peer for allowlisted sender; got %v", got.Authority)
	}
}

// TestResolveSecurityClaim_APIAuthorityFromConfig proves the API claim path
// honors config api_authority too.
func TestResolveSecurityClaim_APIAuthorityFromConfig(t *testing.T) {
	sec := core.DefaultClaimSecurityConfig()
	sec.APIAuthority = core.AuthorityPeer // matches the shipped default since v1.7.0
	got := ResolveSecurityClaim(AuthorityAPIKey, nil, sec)
	if got.Authority != core.AuthorityPeer {
		t.Fatalf("config api_authority=Peer should govern API claim; got %v", got.Authority)
	}
}

// TestResolveSecurityClaim_PreResolvedPrincipalBypassesConfig proves the RBAC
// resolution-plumbing seam: when a ChannelClaimContext carries a non-nil
// PreResolvedPrincipal, the claim is built directly from its role-derived authority
// and config-based resolution is bypassed. Here the allowlist config would otherwise
// resolve Peer, but the pre-resolved Operator wins.
func TestResolveSecurityClaim_PreResolvedPrincipalBypassesConfig(t *testing.T) {
	op := core.AuthorityOperator
	claim := &ChannelClaimContext{
		SenderID: "peer-1", ChatID: "peer-1", Platform: "telegram",
		SenderInAllowlist: true, AllowlistConfigured: true, // would resolve Peer
		PreResolvedPrincipal: &core.PrincipalResolution{Authority: op},
	}
	got := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig())
	if got.Authority != core.AuthorityOperator {
		t.Fatalf("pre-resolved Operator authority should govern; got %v", got.Authority)
	}
	if got.SenderID != "peer-1" || got.Channel != "telegram" {
		t.Fatalf("pre-resolved claim lost sender/channel: %+v", got)
	}
}

// TestResolveSecurityClaim_CarriesPrincipalResolution is the regression guard for the
// empty-seam defect that shipped the RBAC per-role tool policy inert: the resolved
// principal (its ROLE) MUST be threaded onto the returned SecurityClaim, or the
// per-role tool policy rule (internal/agent/policy) always no-ops because
// SecurityClaim.PrincipalResolution is nil. This test fails if that wiring is dropped.
func TestResolveSecurityClaim_CarriesPrincipalResolution(t *testing.T) {
	principal := &core.PrincipalResolution{
		Role:      core.RolePeer,
		Authority: core.RoleToAuthority(core.RolePeer),
	}
	claim := &ChannelClaimContext{
		SenderID: "user-7", ChatID: "chat-7", Platform: "telegram",
		PreResolvedPrincipal: principal,
	}
	got := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig())
	if got.PrincipalResolution == nil {
		t.Fatal("live claim dropped PrincipalResolution — per-role tool policy would never enforce")
	}
	if got.PrincipalResolution.Role != core.RolePeer {
		t.Fatalf("claim carried role %q, want %q", got.PrincipalResolution.Role, core.RolePeer)
	}
}

// TestResolveSecurityClaim_NilPreResolvedPreservesBehavior is the no-behavior-
// change proof for Phase 1: with PreResolvedAuthority nil (every Phase 1 path),
// resolution is identical to before — an allowlisted sender resolves to Peer.
func TestResolveSecurityClaim_NilPreResolvedPreservesBehavior(t *testing.T) {
	claim := &ChannelClaimContext{
		SenderID: "peer-1", ChatID: "peer-1", Platform: "telegram",
		SenderInAllowlist: true, AllowlistConfigured: true,
		PreResolvedPrincipal: nil,
	}
	got := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig())
	if got.Authority != core.AuthorityPeer {
		t.Fatalf("nil pre-resolved must preserve Peer for allowlisted sender; got %v", got.Authority)
	}
}
