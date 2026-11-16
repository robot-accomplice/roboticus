package core

import "testing"

// The email channel's sender identity is the SMTP `From:` header, which is
// unauthenticated text chosen by whoever sent the message. It is trusted only
// when the message carries a SenderAuthResult that proves DMARC pass with
// alignment and a local DKIM pass (see TestEmailAuthenticatedBoundSender...).
//
// Granting Operator on a `From:` match therefore turns an attacker-supplied
// header into the owner's credential, and Operator is the only authority that
// clears RiskForbidden at the tool sink (internal/agent/policy/engine_rules.go).
// Without a passing SenderAuthResult, email must top out at the allowlist level.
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
		t.Fatalf("email resolved to %v; expected at most %v without a passing sender authentication", claim.Authority, AuthorityPeer)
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

// The unauthenticated-sender cap must NOT masquerade as an injection-caution
// downgrade. ThreatDowngraded gates durable-memory ingestion
// (pipeline.turnUnsafeToIngest), so if the cap set it, every benign operator email
// turn would be permanently excluded from memory and audit-logged as an
// "injection-caution turn" for a detector that never fired -- trading a privilege
// escalation for silent, permanent memory loss.
func TestEmailCapIsNotReportedAsAThreatDowngrade(t *testing.T) {
	sec := DefaultClaimSecurityConfig()
	const owner = "owner@example.com"

	claim := ResolveChannelClaim(&ChannelClaimContext{
		SenderID: owner, ChatID: owner, Channel: "email",
		OperatorSenderIDs: []string{owner},
	}, sec)

	if claim.Authority > UnauthenticatedSenderCeiling {
		t.Fatalf("precondition: expected the cap to bind, got authority %v", claim.Authority)
	}
	if claim.ThreatDowngraded {
		t.Fatal("the unauthenticated-sender cap set ThreatDowngraded; this turn would be dropped from durable memory as injection-caution")
	}
	if !claim.SenderUnauthenticated {
		t.Fatal("the cap bound but did not record its own reason, so nothing downstream can tell why authority was limited")
	}
}

// And the real threat ceiling must still report itself, or separating the signals
// would have disabled the memory protection that actually matters.
func TestThreatCautionStillReportsAThreatDowngrade(t *testing.T) {
	sec := DefaultClaimSecurityConfig()
	const owner = "12345678"

	claim := ResolveChannelClaim(&ChannelClaimContext{
		SenderID: owner, ChatID: owner, Channel: "telegram",
		OperatorSenderIDs: []string{owner},
		ThreatIsCaution:   true,
	}, sec)

	if !claim.ThreatDowngraded {
		t.Fatal("injection caution no longer reports ThreatDowngraded; suspect turns would be ingested as durable memory")
	}
}
