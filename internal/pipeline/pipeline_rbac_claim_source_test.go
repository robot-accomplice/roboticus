package pipeline

import (
	"testing"

	"roboticus/internal/core"
)

// The RBAC pre-resolved authority path must label its claim source as RBAC, not the
// allow-list. WHY: the audit trail (and denial remediation copy) keys on the source;
// mislabeling an RBAC-resolved turn as "channel_allow_list" misattributes how the
// authority was actually derived.
func TestResolveSecurityClaim_RBACSource(t *testing.T) {
	auth := core.AuthorityPeer
	claim := &ChannelClaimContext{PreResolvedPrincipal: &core.PrincipalResolution{Authority: auth}, SenderID: "555", Platform: "telegram"}

	got := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig())
	if got.Authority != core.AuthorityPeer {
		t.Fatalf("authority = %v, want Peer", got.Authority)
	}
	found := false
	for _, s := range got.Sources {
		if s == core.ClaimSourceRBAC {
			found = true
		}
	}
	if !found {
		t.Fatalf("claim sources = %v, want ClaimSourceRBAC", got.Sources)
	}
}
