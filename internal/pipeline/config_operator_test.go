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
		SenderID: "1000000001", ChatID: "1000000001", Platform: "telegram",
		SenderInAllowlist: true, AllowlistConfigured: true,
		OperatorSenderIDs: []string{"1000000001"},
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
		OperatorSenderIDs: []string{"1000000001"},
	}
	got := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig())
	if got.Authority != core.AuthorityPeer {
		t.Fatalf("non-operator allowlisted peer should stay Peer, got %v", got.Authority)
	}
}

// The configured operator (the owner) is an un-downgradable FLOOR on the RBAC
// fast-path: a low-role RBAC binding for the owner's own identity must not lock them
// out of their own agent. RBAC-vs-config operator identity are unified here so the
// owner always keeps at least Operator, while an RBAC binding still governs everyone else.
func TestResolveSecurityClaim_OwnerFloorsRBACDowngrade(t *testing.T) {
	peer := core.AuthorityPeer

	// Owner (matches operator_sender_ids) with a stale peer RBAC binding -> floored to Operator.
	ownerClaim := &ChannelClaimContext{
		SenderID: "owner-1", ChatID: "owner-1", Platform: "telegram",
		OperatorSenderIDs:    []string{"owner-1"},
		PreResolvedPrincipal: &core.PrincipalResolution{Authority: peer},
	}
	got := ResolveSecurityClaim(AuthorityChannel, ownerClaim, core.DefaultClaimSecurityConfig())
	if got.Authority != core.AuthorityOperator {
		t.Fatalf("owner with a low RBAC binding must floor at Operator, got %v", got.Authority)
	}
	var hasOperatorSource bool
	for _, s := range got.Sources {
		if s == core.ClaimSourceOperatorIdentity {
			hasOperatorSource = true
		}
	}
	if !hasOperatorSource {
		t.Fatalf("floored owner claim must record the operator-identity source, got %v", got.Sources)
	}

	// A NON-owner with the same peer RBAC binding is unaffected — RBAC still governs.
	otherClaim := &ChannelClaimContext{
		SenderID: "someone-else", ChatID: "someone-else", Platform: "telegram",
		OperatorSenderIDs:    []string{"owner-1"},
		PreResolvedPrincipal: &core.PrincipalResolution{Authority: peer},
	}
	got = ResolveSecurityClaim(AuthorityChannel, otherClaim, core.DefaultClaimSecurityConfig())
	if got.Authority != core.AuthorityPeer {
		t.Fatalf("non-owner RBAC binding must stay Peer (no escalation), got %v", got.Authority)
	}
}
