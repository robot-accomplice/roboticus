package core

import "testing"

// The email channel's sender identity is the SMTP `From:` header, which is
// unauthenticated text chosen by whoever sent the message. Nothing in this
// process verifies it: internal/channel/dkim.go has no production caller, so
// the DKIM verifier is dead code.
//
// Granting Operator on a `From:` match therefore turns an attacker-supplied
// header into the owner's credential, and Operator is the only authority that
// clears RiskForbidden at the tool sink (internal/agent/policy/engine_rules.go).
// Until sender authentication actually runs, email must top out at the
// allowlist level.
//
// This test fails if anyone re-grants Operator to email, which is the whole
// point: the previous defect was invisible precisely because no test asserted
// the boundary.
func TestEmailSenderMatchingOperatorIdentityIsCappedBelowOperator(t *testing.T) {
	sec := DefaultClaimSecurityConfig()
	const attackerChosenFrom = "owner@example.com"

	claim := ResolveChannelClaim(&ChannelClaimContext{
		SenderID:          attackerChosenFrom,
		ChatID:            attackerChosenFrom,
		Channel:           "email",
		OperatorSenderIDs: []string{attackerChosenFrom},
	}, sec)

	if claim.Authority >= AuthorityOperator {
		t.Fatalf("email sender matching operator_sender_ids resolved to %v; an unauthenticated From: header must not confer Operator", claim.Authority)
	}
	if claim.Authority > AuthorityPeer {
		t.Fatalf("email resolved to %v; expected at most %v while sender authentication is unwired", claim.Authority, AuthorityPeer)
	}
}

// trusted_sender_ids is the same shape and defaults to Operator, so it needs
// the same cap; capping only the operator-identity layer would leave the
// identical hole one config key away.
func TestEmailSenderMatchingTrustedSenderIDsIsCappedBelowOperator(t *testing.T) {
	sec := DefaultClaimSecurityConfig()
	const attackerChosenFrom = "trusted@example.com"

	claim := ResolveChannelClaim(&ChannelClaimContext{
		SenderID:         attackerChosenFrom,
		ChatID:           attackerChosenFrom,
		Channel:          "email",
		TrustedSenderIDs: []string{attackerChosenFrom},
	}, sec)

	if claim.Authority >= AuthorityOperator {
		t.Fatalf("email sender matching trusted_sender_ids resolved to %v; expected below Operator", claim.Authority)
	}
}

// The cap must be specific to unauthenticated-sender channels. A channel with
// an authenticated account identity keeps its Operator grant, or this fix would
// silently break every other channel's owner recognition.
func TestAuthenticatedChannelStillGrantsOperatorToTheOperatorIdentity(t *testing.T) {
	sec := DefaultClaimSecurityConfig()
	const operatorID = "12345678"

	claim := ResolveChannelClaim(&ChannelClaimContext{
		SenderID:          operatorID,
		ChatID:            operatorID,
		Channel:           "telegram",
		OperatorSenderIDs: []string{operatorID},
	}, sec)

	if claim.Authority != AuthorityOperator {
		t.Fatalf("telegram operator identity resolved to %v; want %v -- the cap must not leak to authenticated channels", claim.Authority, AuthorityOperator)
	}
}
