package core

import "testing"

// TestComposeClaim_OperatorIdentity_YieldsCreator proves the operator's own
// channel identity resolves to Creator authority (the operator == the owner;
// there is no separate Operator enum level), via the dedicated
// ClaimSourceOperatorIdentity grant — independent of the allowlist/trusted
// layers. This is the fix for the operator-channel-authority-recognition bug:
// before it, a Telegram operator topped out at Peer (allowlist grant only).
func TestComposeClaim_OperatorIdentity_YieldsCreator(t *testing.T) {
	sec := DefaultClaimSecurityConfig()
	ctx := &ChannelClaimContext{
		SenderID: "8086033392", ChatID: "8086033392", Channel: "telegram",
		SenderInAllowlist: true, AllowlistConfigured: true,
		OperatorSenderIDs: []string{"8086033392"},
	}
	claim := ResolveChannelClaim(ctx, sec)
	if claim.Authority != AuthorityCreator {
		t.Errorf("operator identity should resolve to Creator, got %v", claim.Authority)
	}
	if !containsSource(claim.Sources, ClaimSourceOperatorIdentity) {
		t.Error("expected OperatorIdentity source")
	}
}

// TestComposeClaim_OperatorIdentityByChatID matches the operator on ChatID (1:1
// chats where SenderID and ChatID differ but the operator is identified by chat).
func TestComposeClaim_OperatorIdentityByChatID(t *testing.T) {
	sec := DefaultClaimSecurityConfig()
	ctx := &ChannelClaimContext{
		SenderID: "u1", ChatID: "c1", Channel: "telegram",
		SenderInAllowlist: true, AllowlistConfigured: true,
		OperatorSenderIDs: []string{"c1"},
	}
	claim := ResolveChannelClaim(ctx, sec)
	if claim.Authority != AuthorityCreator {
		t.Errorf("operator-by-chatID should resolve to Creator, got %v", claim.Authority)
	}
}

// TestComposeClaim_NonOperatorAllowlistedPeer_StaysPeer is the multi-user-safety
// guard: an allowlisted sender who is NOT the operator must stay Peer. The
// operator grant must never leak to other allowlisted peers.
func TestComposeClaim_NonOperatorAllowlistedPeer_StaysPeer(t *testing.T) {
	sec := DefaultClaimSecurityConfig()
	ctx := &ChannelClaimContext{
		SenderID: "someone-else", ChatID: "other-chat", Channel: "telegram",
		SenderInAllowlist: true, AllowlistConfigured: true,
		OperatorSenderIDs: []string{"8086033392"},
	}
	claim := ResolveChannelClaim(ctx, sec)
	if claim.Authority != AuthorityPeer {
		t.Errorf("non-operator allowlisted peer should stay Peer, got %v", claim.Authority)
	}
}
