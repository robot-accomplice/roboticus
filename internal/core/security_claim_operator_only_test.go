package core

import "testing"

// Jon, 2026-11-17: "Only the operator may instruct the EA to do anything." On Slack a message from
// any other sender is data, not an instruction. These cases pin WHO is refused: an allowlisted
// Slack peer is exactly the confused-deputy sender the rule exists for, so it must be refused even
// though the allowlist admits it. A non-Slack channel is not yet under the rule (that needs a
// separate decision), so it must stay unaffected.
func TestInstructionRefused(t *testing.T) {
	sec := DefaultClaimSecurityConfig()
	slack := func(senderID string, inAllowlist bool, operatorIDs ...string) *SecurityClaim {
		c := ResolveChannelClaim(&ChannelClaimContext{
			SenderID: senderID, ChatID: "C0CHAN", Channel: "slack",
			SenderInAllowlist: inAllowlist, AllowlistConfigured: true,
			OperatorSenderIDs: operatorIDs,
		}, sec)
		return &c
	}

	cases := []struct {
		name    string
		claim   *SecurityClaim
		refused bool
	}{
		{"slack allowlisted peer", slack("U0PEER", true, "U0OP"), true},
		{"slack unlisted sender", slack("U0STRANGER", false, "U0OP"), true},
		{"slack operator identity", slack("U0OP", true, "U0OP"), false},
		{"slack self-generated", &SecurityClaim{Channel: "slack", Authority: AuthoritySelfGenerated}, true},
		{"slack operator downgraded by threat caution", &SecurityClaim{Channel: "slack", Authority: AuthorityPeer, ThreatDowngraded: true}, true},
		{"telegram allowlisted peer", &SecurityClaim{Channel: "telegram", Authority: AuthorityPeer}, false},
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
