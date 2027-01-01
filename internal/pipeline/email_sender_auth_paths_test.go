package pipeline

import (
	"testing"

	"roboticus/internal/core"
)

// The ceiling is lifted on both resolution paths (the RBAC fast path and the channel mode switch)
// only for a bound sender with a real DMARC pass with alignment and a local DKIM pass.
func TestEmailSenderAuthLiftsCeilingOnEveryPathOnlyForBoundSender(t *testing.T) {
	sec := core.DefaultClaimSecurityConfig()
	const owner = "owner@example.com"
	principal := &core.PrincipalResolution{UserID: "u1", Role: "operator", Authority: core.AuthorityOperator}
	pass := &core.SenderAuthResult{Authenticated: true, DMARC: "pass", Aligned: true}

	paths := map[string]func(from string, auth *core.SenderAuthResult) *ChannelClaimContext{
		"rbac fast path": func(from string, auth *core.SenderAuthResult) *ChannelClaimContext {
			return &ChannelClaimContext{SenderID: from, ChatID: from, Platform: "email", PreResolvedPrincipal: principal, SenderAuth: auth}
		},
		"operator identity": func(from string, auth *core.SenderAuthResult) *ChannelClaimContext {
			return &ChannelClaimContext{SenderID: from, ChatID: from, Platform: "email", OperatorSenderIDs: []string{owner}, SenderAuth: auth}
		},
	}
	for name, mk := range paths {
		t.Run(name, func(t *testing.T) {
			if got := ResolveSecurityClaim(AuthorityChannel, mk(owner, pass), sec); got.Authority != core.AuthorityOperator {
				t.Fatalf("authenticated bound sender resolved to %v, want %v", got.Authority, core.AuthorityOperator)
			}
			if got := ResolveSecurityClaim(AuthorityChannel, mk(owner, nil), sec); got.Authority > core.UnauthenticatedSenderCeiling {
				t.Fatalf("no sender auth resolved to %v, want at most %v", got.Authority, core.UnauthenticatedSenderCeiling)
			}
		})
	}
	// An unbound sender: the operator-identity path does not match, so nothing binds it.
	unbound := &ChannelClaimContext{SenderID: "stranger@example.com", ChatID: "stranger@example.com", Platform: "email", OperatorSenderIDs: []string{owner}, SenderAuth: pass}
	if got := ResolveSecurityClaim(AuthorityChannel, unbound, sec); got.Authority > core.UnauthenticatedSenderCeiling {
		t.Fatalf("authenticated unbound sender resolved to %v, want at most %v", got.Authority, core.UnauthenticatedSenderCeiling)
	}
}
