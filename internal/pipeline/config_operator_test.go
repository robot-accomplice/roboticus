package pipeline

import (
	"testing"

	"roboticus/internal/core"
)

// TestResolveSecurityClaim_OperatorIdentity_YieldsOperator proves the operator's
// channel identity flows cfg -> pipeline.ChannelClaimContext -> core resolver and
// resolves to Operator (the WS-AUTHORITY wiring). Before it, a Telegram operator
// topped out at Peer (allowlist grant only).
func TestResolveSecurityClaim_OperatorIdentity_YieldsOperator(t *testing.T) {
	claim := &ChannelClaimContext{
		SenderID: "8086033392", ChatID: "8086033392", Platform: "telegram",
		SenderInAllowlist: true, AllowlistConfigured: true,
		OperatorSenderIDs: []string{"8086033392"},
	}
	got := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig())
	if got.Authority != core.AuthorityOperator {
		t.Fatalf("operator identity should resolve to Operator, got %v", got.Authority)
	}
}

// TestResolveSecurityClaim_NonOperatorPeer_StaysPeer is the multi-user-safety
// guard at the pipeline boundary: an allowlisted non-operator stays Peer.
func TestResolveSecurityClaim_NonOperatorPeer_StaysPeer(t *testing.T) {
	claim := &ChannelClaimContext{
		SenderID: "someone-else", ChatID: "other", Platform: "telegram",
		SenderInAllowlist: true, AllowlistConfigured: true,
		OperatorSenderIDs: []string{"8086033392"},
	}
	got := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig())
	if got.Authority != core.AuthorityPeer {
		t.Fatalf("non-operator allowlisted peer should stay Peer, got %v", got.Authority)
	}
}
