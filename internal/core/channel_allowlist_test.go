package core

import "testing"

// ChannelAllowlist answers the question core.ResolveChannelClaim's layer-1 grant asks:
// is an allowlist configured for this channel, and is this sender in it?
//
// The daemon's previous answer, isSenderAllowed, returned `true` from BOTH branches. It
// never read senderID or chatID, and it consulted security.filesystem.deny_on_empty_allowlist
// -- a FILESYSTEM flag -- to answer a CHANNEL question. Its three callers additionally
// hardcoded AllowlistConfigured:true, so `AllowlistConfigured && SenderInAllowlist` was
// unconditionally true and EVERY inbound sender was granted allowlist authority (Peer by
// default), which clears RiskCaution at the tool sinks.
func TestChannelAllowlist(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Channels.Telegram = &TelegramConfig{AllowedChatIDs: []int64{111, 222}}
	cfg.Channels.Discord = &DiscordConfig{AllowedGuildIDs: []string{"guild-a"}}
	cfg.Channels.Email = &EmailConfig{AllowedSenders: []string{"owner@example.com"}}
	cfg.Channels.Signal = &SignalConfig{}

	cases := []struct {
		name                        string
		platform, senderID, chatID  string
		wantConfigured, wantAllowed bool
	}{
		{"telegram chat in the allowlist", "telegram", "999", "111", true, true},
		{"telegram chat NOT in the allowlist", "telegram", "999", "333", true, false},
		{"discord guild in the allowlist", "discord", "user-1", "guild-a", true, true},
		{"discord guild NOT in the allowlist", "discord", "user-1", "guild-z", true, false},
		{"email sender in the allowlist", "email", "owner@example.com", "owner@example.com", true, true},
		{"email sender NOT in the allowlist", "email", "attacker@evil.example", "attacker@evil.example", true, false},
		// An empty allowlist is NOT "allow everyone": it means nothing was authorised, so
		// the layer grants nothing and the sender falls to whatever else grants.
		{"signal with an empty allowlist", "signal", "+15550001111", "+15550001111", false, false},
		// A channel with no config section at all cannot have an allowlist grant.
		{"whatsapp section absent", "whatsapp", "+15550002222", "+15550002222", false, false},
		{"unknown platform", "carrier-pigeon", "x", "y", false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			configured, allowed := cfg.ChannelAllowlist(tc.platform, tc.senderID, tc.chatID)
			if configured != tc.wantConfigured || allowed != tc.wantAllowed {
				t.Fatalf("ChannelAllowlist(%q,%q,%q) = (configured=%v, allowed=%v), want (%v, %v)",
					tc.platform, tc.senderID, tc.chatID, configured, allowed, tc.wantConfigured, tc.wantAllowed)
			}
		})
	}
}

// The layer-1 grant must not fire for a sender who is not in the allowlist.
func TestUnlistedSenderGetsNoAllowlistGrant(t *testing.T) {
	sec := DefaultClaimSecurityConfig()
	claim := ResolveChannelClaim(&ChannelClaimContext{
		SenderID: "stranger", ChatID: "333", Channel: "telegram",
		AllowlistConfigured: true, SenderInAllowlist: false,
	}, sec)
	if claim.Authority >= sec.AllowlistAuthority {
		t.Fatalf("unlisted sender resolved to %v, at or above the allowlist grant %v", claim.Authority, sec.AllowlistAuthority)
	}
}
