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
	sec.APIAuthority = core.AuthorityPeer // default is Operator
	got := ResolveSecurityClaim(AuthorityAPIKey, nil, sec)
	if got.Authority != core.AuthorityPeer {
		t.Fatalf("config api_authority=Peer should govern API claim; got %v", got.Authority)
	}
}

// TestResolveSecurityClaim_PreResolvedAuthorityBypassesConfig proves the Phase 1
// resolution-plumbing seam: when a ChannelClaimContext carries a non-nil
// PreResolvedAuthority, the claim is built directly from it and config-based
// resolution is bypassed. Here the allowlist config would otherwise resolve
// Peer, but the pre-resolved Operator wins.
func TestResolveSecurityClaim_PreResolvedAuthorityBypassesConfig(t *testing.T) {
	op := core.AuthorityOperator
	claim := &ChannelClaimContext{
		SenderID: "peer-1", ChatID: "peer-1", Platform: "telegram",
		SenderInAllowlist: true, AllowlistConfigured: true, // would resolve Peer
		PreResolvedAuthority: &op,
	}
	got := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig())
	if got.Authority != core.AuthorityOperator {
		t.Fatalf("pre-resolved Operator authority should govern; got %v", got.Authority)
	}
	if got.SenderID != "peer-1" || got.Channel != "telegram" {
		t.Fatalf("pre-resolved claim lost sender/channel: %+v", got)
	}
}

// TestResolveSecurityClaim_NilPreResolvedPreservesBehavior is the no-behavior-
// change proof for Phase 1: with PreResolvedAuthority nil (every Phase 1 path),
// resolution is identical to before — an allowlisted sender resolves to Peer.
func TestResolveSecurityClaim_NilPreResolvedPreservesBehavior(t *testing.T) {
	claim := &ChannelClaimContext{
		SenderID: "peer-1", ChatID: "peer-1", Platform: "telegram",
		SenderInAllowlist: true, AllowlistConfigured: true,
		PreResolvedAuthority: nil,
	}
	got := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig())
	if got.Authority != core.AuthorityPeer {
		t.Fatalf("nil pre-resolved must preserve Peer for allowlisted sender; got %v", got.Authority)
	}
}
