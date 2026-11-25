package core

import "testing"

const boundFrom = "owner@example.com"

func passingSenderAuth() *SenderAuthResult {
	return &SenderAuthResult{Authenticated: true, DMARC: "pass", Aligned: true, FromDomain: "example.com", HeaderFromDomain: "example.com"}
}

func emailClaim(from string, auth *SenderAuthResult) SecurityClaim {
	return ResolveChannelClaim(&ChannelClaimContext{
		SenderID: from, ChatID: from, Channel: "email",
		OperatorSenderIDs: []string{boundFrom},
		SenderAuth:        auth,
	}, DefaultClaimSecurityConfig())
}

// A real DMARC pass with alignment, plus a local DKIM pass, for a sender bound to a configured
// identity is the only way email leaves the Peer ceiling.
func TestEmailAuthenticatedBoundSenderLiftsCeiling(t *testing.T) {
	if got := emailClaim(boundFrom, passingSenderAuth()); got.Authority != AuthorityOperator {
		t.Fatalf("authenticated bound sender resolved to %v, want %v", got.Authority, AuthorityOperator)
	}
}

// Every way of not proving the sender keeps the Peer ceiling, and an authenticated sender who is
// not bound to any identity gets nothing from authentication alone.
func TestEmailEverythingElseKeepsPeerCeiling(t *testing.T) {
	notDMARC := passingSenderAuth()
	notDMARC.DMARC = "fail"
	unaligned := passingSenderAuth()
	unaligned.Aligned = false
	noLocalDKIM := passingSenderAuth()
	noLocalDKIM.Authenticated = false

	cases := map[string]SecurityClaim{
		"no sender auth":         emailClaim(boundFrom, nil),
		"dmarc not pass":         emailClaim(boundFrom, notDMARC),
		"dmarc not aligned":      emailClaim(boundFrom, unaligned),
		"local dkim not passed":  emailClaim(boundFrom, noLocalDKIM),
		"authenticated, unbound": emailClaim("stranger@example.com", passingSenderAuth()),
	}
	for name, claim := range cases {
		t.Run(name, func(t *testing.T) {
			if claim.Authority > UnauthenticatedSenderCeiling || claim.Ceiling > UnauthenticatedSenderCeiling {
				t.Fatalf("authority=%v ceiling=%v exceed %v", claim.Authority, claim.Ceiling, UnauthenticatedSenderCeiling)
			}
		})
	}
}

func TestNilSenderAuthIsNotAligned(t *testing.T) {
	if (*SenderAuthResult)(nil).DMARCAligned() {
		t.Fatal("nil result must not read as aligned")
	}
}
