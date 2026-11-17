package core

import "testing"

// Jon, 2026-11-17: "Only the operator may instruct the EA to do anything." A message from any other
// sender is data, not an instruction. These cases pin WHO is refused: an allowlisted peer on any
// messaging channel is exactly the confused-deputy sender the rule exists for, so it must be refused
// even though the allowlist admits it. The rule is fail-closed: a channel the code does not know yet
// is refused too. Only the system's own surfaces are exempt, so a scheduled job and the key-gated
// local API keep working.
func TestInstructionRefused(t *testing.T) {
	sec := DefaultClaimSecurityConfig()
	inbound := func(channel, senderID string, inAllowlist bool, operatorIDs ...string) *SecurityClaim {
		c := ResolveChannelClaim(&ChannelClaimContext{
			SenderID: senderID, ChatID: "chat-1", Channel: channel,
			SenderInAllowlist: inAllowlist, AllowlistConfigured: true,
			OperatorSenderIDs: operatorIDs,
		}, sec)
		return &c
	}

	// An email From: address is spoofable. The operator's address counts only when the provider
	// verified it (DMARC pass, aligned); see CapUnauthenticatedSenderChannel.
	verifiedEmail := func(senderID string) *SecurityClaim {
		c := ResolveChannelClaim(&ChannelClaimContext{
			SenderID: senderID, ChatID: senderID, Channel: channelEmail,
			SenderInAllowlist: true, AllowlistConfigured: true,
			OperatorSenderIDs: []string{"op@example.com"},
			SenderAuth:        &SenderAuthResult{Authenticated: true, DMARC: "pass", Aligned: true},
		}, sec)
		c = CapUnauthenticatedSenderChannel(c)
		return &c
	}

	cases := []struct {
		name    string
		claim   *SecurityClaim
		refused bool
	}{
		{"slack allowlisted peer", inbound("slack", "U0PEER", true, "U0OP"), true},
		{"slack unlisted sender", inbound("slack", "U0STRANGER", false, "U0OP"), true},
		{"slack operator identity", inbound("slack", "U0OP", true, "U0OP"), false},
		{"slack self-generated", &SecurityClaim{Channel: "slack", Authority: AuthoritySelfGenerated}, true},
		{"slack operator downgraded by threat caution", &SecurityClaim{Channel: "slack", Authority: AuthorityPeer, ThreatDowngraded: true}, true},
		// Mail is the confused-deputy twin of Slack: an allowlisted correspondent asks the EA to
		// read_mail and forward what it finds.
		{"email allowlisted peer", inbound(channelEmail, "peer@example.com", true, "op@example.com"), true},
		{"email operator identity, verified", verifiedEmail("op@example.com"), false},
		// A forged From: carrying the operator's address must not instruct the EA.
		{"email operator address unverified", inbound(channelEmail, "op@example.com", true, "op@example.com"), true},
		{"telegram allowlisted peer", inbound("telegram", "123", true, "999"), true},
		{"discord allowlisted peer", inbound("discord", "123", true, "999"), true},
		{"signal allowlisted peer", inbound("signal", "+15550001", true, "+15559999"), true},
		{"whatsapp allowlisted peer", inbound("whatsapp", "15550001", true, "15559999"), true},
		{"matrix allowlisted peer", inbound("matrix", "@peer:example.org", true, "@op:example.org"), true},
		{"telegram operator identity", inbound("telegram", "999", true, "999"), false},
		// Fail closed: a new adapter is under the rule before anyone remembers to list it.
		{"unlisted future channel peer", &SecurityClaim{Channel: "newchat", Authority: AuthorityPeer}, true},
		{"channel turn with no claim context", &SecurityClaim{Channel: "unknown", Authority: AuthorityExternal}, true},
		// Anyone in the room can speak to the ambient microphone; that voice is not the operator.
		{"ambient listen", &SecurityClaim{Channel: "listen", Authority: AuthorityExternal}, true},
		// The system's own surfaces. A cron run is capped at its creator's authority elsewhere; the
		// local API is loopback-bound and key-gated; the control surface resolves to Operator.
		{"cron run", &SecurityClaim{Channel: "cron", Authority: AuthoritySelfGenerated}, false},
		{"local api key", &SecurityClaim{Channel: "api", Authority: AuthorityPeer}, false},
		{"control surface", &SecurityClaim{Channel: "control", Authority: AuthorityOperator}, false},
		// An inbound message with no platform resolves to an empty channel. It is not a system surface.
		{"empty channel peer", &SecurityClaim{Authority: AuthorityPeer}, true},
		{"nil claim", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.claim.InstructionRefused(); got != tc.refused {
				t.Fatalf("InstructionRefused() = %v, want %v (claim %+v)", got, tc.refused, tc.claim)
			}
		})
	}
}
