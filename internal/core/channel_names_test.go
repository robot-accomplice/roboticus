package core

import "testing"

// ChannelIsConnector decides whether the operator's own message can stand as an approval.
//
// WHY IT MATTERS: the control surface and the HTTP API both resolve to Operator authority with no
// person in a conversation. If either counted as a connector, every gated call made from the CLI,
// the TUI, the dashboard or the API would auto-approve itself and the gate would be gone.
func TestChannelIsConnector_RefusesEverySystemSurface(t *testing.T) {
	for _, name := range []string{ChannelControl, ChannelAPI, ChannelCron, ChannelListen, ChannelUnknown} {
		if ChannelIsConnector(name) {
			t.Errorf("%q counted as a connector", name)
		}
	}
}

// THESE NAMES ARE WHY THE SET IS AN ALLOWLIST. Every one of them is written as a Platform by
// production code, and resolveSecurityClaimUncapped passes the caller's Platform through as the
// Channel on the RBAC fast path. A denylist of system channels held none of them, so each one read
// as a chat connector. "websocket" is the dashboard control surface, which resolves to Operator.
func TestChannelIsConnector_RefusesTheNonChatPlatformsCallersWrite(t *testing.T) {
	for _, name := range []string{"websocket", "tui", "benchmark", "agency", "video", "camera", "voice", "a2a", "web"} {
		if ChannelIsConnector(name) {
			t.Errorf("%q counted as a connector", name)
		}
	}
}

// An empty channel is NOT a connector. A claim with no channel carries no proof that a person
// wrote anything, so it must fail closed.
func TestChannelIsConnector_RefusesTheEmptyName(t *testing.T) {
	for _, name := range []string{"", "   "} {
		if ChannelIsConnector(name) {
			t.Errorf("%q counted as a connector", name)
		}
	}
}

// Every chat connector is admitted, whatever case or padding the caller wrote.
func TestChannelIsConnector_AdmitsEveryChatConnector(t *testing.T) {
	for _, name := range []string{
		ChannelTelegram, ChannelSlack, ChannelDiscord, ChannelWhatsApp,
		ChannelSignal, ChannelMatrix, ChannelEmail,
		"Telegram", "  slack  ",
	} {
		if !ChannelIsConnector(name) {
			t.Errorf("%q did not count as a connector", name)
		}
	}
}

// A chat id can hold a colon of its own. A Matrix user id is "@jon:matrix.org", and Matrix is a
// listed connector, so a split on the first colon alone would read the id as the platform "@jon".
// The owner's own address would then stop matching.
func TestSplitQualifiedAddress_AColonInsideAnIDIsNotASeparator(t *testing.T) {
	if _, _, ok := SplitQualifiedAddress("@jon:matrix.org"); ok {
		t.Error("a bare Matrix user id was read as a qualified address")
	}
	platform, id, ok := SplitQualifiedAddress("matrix:@jon:matrix.org")
	if !ok || platform != "matrix" || id != "@jon:matrix.org" {
		t.Errorf("a qualified Matrix address did not split whole: %q %q %v", platform, id, ok)
	}
}

// security.operator_sender_ids carries BOTH forms. A bare entry is every config written before
// qualified entries existed, so it must keep granting Operator on any platform. A qualified entry
// names one platform, so it must not grant Operator on another.
func TestMatchesOperatorIdentity_QualifiedEntryBindsToItsPlatform(t *testing.T) {
	bare := []string{"8086033392"}
	if !MatchesOperatorIdentity("telegram", "8086033392", "", bare) {
		t.Error("a bare entry stopped matching: every existing config would lose operator authority")
	}
	if !MatchesOperatorIdentity("discord", "8086033392", "", bare) {
		t.Error("a bare entry is not an address, so it must match on any platform")
	}

	qualified := []string{"telegram:8086033392"}
	if !MatchesOperatorIdentity("telegram", "8086033392", "", qualified) {
		t.Error("a qualified entry did not match its own platform")
	}
	if MatchesOperatorIdentity("discord", "8086033392", "", qualified) {
		t.Error("a telegram entry granted operator authority on Discord")
	}
	if MatchesOperatorIdentity("", "8086033392", "", qualified) {
		t.Error("a qualified entry matched a sender whose platform is unknown")
	}
}
