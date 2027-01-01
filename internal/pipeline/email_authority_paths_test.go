package pipeline

import (
	"testing"

	"roboticus/internal/core"
)

// The email authority ceiling was first written inside core.ResolveChannelClaim, which
// has ONE production caller: the AuthorityChannel arm of ResolveSecurityClaim's mode
// switch. The RBAC pre-resolved-principal fast path returns before that switch, and the
// daemon wires a pre-resolved principal for EVERY inbound message. So the ceiling was
// real, tested, documented, and completely bypassed for any email sender with an RBAC
// binding -- who reached Operator, the only level that clears RiskForbidden at the tool
// sink (bash, wallet, config_set).
//
// Every path is enumerated here rather than the one path the fix was written against.
// That is the whole point: the previous test suite pinned Platform "telegram" or left it
// unset on every RBAC case, so nothing could have caught this.
func TestNoEmailPathReachesOperatorAuthority(t *testing.T) {
	sec := core.DefaultClaimSecurityConfig()
	const victim = "owner@example.com"

	operatorPrincipal := &core.PrincipalResolution{
		UserID: "u1", UserName: "owner", Role: "operator", Authority: core.AuthorityOperator,
	}
	restrictedPrincipal := &core.PrincipalResolution{
		UserID: "u1", UserName: "owner", Role: "external", Authority: core.AuthorityExternal,
	}

	cases := []struct {
		name  string
		mode  AuthorityMode
		claim *ChannelClaimContext
	}{
		{
			name: "RBAC binding grants operator role over a spoofable From header",
			mode: AuthorityChannel,
			claim: &ChannelClaimContext{
				SenderID: victim, ChatID: victim, Platform: "email",
				PreResolvedPrincipal: operatorPrincipal,
			},
		},
		{
			// The owner floor raises the owner to sec.OperatorAuthority even when their
			// RBAC role is deliberately restrictive.
			name: "owner floor over a restrictive RBAC binding",
			mode: AuthorityChannel,
			claim: &ChannelClaimContext{
				SenderID: victim, ChatID: victim, Platform: "email",
				OperatorSenderIDs:    []string{victim},
				PreResolvedPrincipal: restrictedPrincipal,
			},
		},
		{
			name: "config operator identity, no RBAC binding",
			mode: AuthorityChannel,
			claim: &ChannelClaimContext{
				SenderID: victim, ChatID: victim, Platform: "email",
				OperatorSenderIDs: []string{victim},
			},
		},
		{
			name: "trusted_sender_ids, no RBAC binding",
			mode: AuthorityChannel,
			claim: &ChannelClaimContext{
				SenderID: victim, ChatID: victim, Platform: "email",
				TrustedSenderIDs: []string{victim},
			},
		},
		{
			// A mode mismatch must not become an escalation route either.
			name: "control-surface mode claiming an email platform",
			mode: AuthorityControlSurface,
			claim: &ChannelClaimContext{
				SenderID: victim, ChatID: victim, Platform: "email",
				PreResolvedPrincipal: operatorPrincipal,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveSecurityClaim(tc.mode, tc.claim, sec)
			if got.Channel != "email" {
				t.Fatalf("fixture resolved Channel=%q; the cap keys on the channel, so this case proves nothing", got.Channel)
			}
			if got.Authority > core.UnauthenticatedSenderCeiling {
				t.Fatalf("authority %v exceeds %v: an unauthenticated From: header reached elevated authority", got.Authority, core.UnauthenticatedSenderCeiling)
			}
			if got.Ceiling > core.UnauthenticatedSenderCeiling {
				t.Fatalf("ceiling %v exceeds %v: a later stage could raise authority back to operator", got.Ceiling, core.UnauthenticatedSenderCeiling)
			}
		})
	}
}

// The cap must not leak to channels whose sender identity IS authenticated, or this
// fix silently breaks owner recognition everywhere else.
func TestAuthenticatedChannelRBACPathStillReachesOperator(t *testing.T) {
	sec := core.DefaultClaimSecurityConfig()
	got := ResolveSecurityClaim(AuthorityChannel, &ChannelClaimContext{
		SenderID: "12345678", ChatID: "12345678", Platform: "telegram",
		PreResolvedPrincipal: &core.PrincipalResolution{
			UserID: "u1", Role: "operator", Authority: core.AuthorityOperator,
		},
	}, sec)
	if got.Authority != core.AuthorityOperator {
		t.Fatalf("telegram RBAC operator resolved to %v, want %v", got.Authority, core.AuthorityOperator)
	}
}
