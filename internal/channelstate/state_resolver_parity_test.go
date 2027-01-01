package channelstate

import (
	"path/filepath"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/mailruntime"
)

// channelByName returns the named channel health row from Channels(), or nil.
func channelByName(rows []Channel, name string) *Channel {
	for i := range rows {
		if rows[i].Name == name {
			c := rows[i]
			return &c
		}
	}
	return nil
}

// TestChannels_TokenBearingChannelsShareResolverContract pins the global invariant
// behind #17 + auditor residual #5: every token-bearing channel (telegram, whatsapp,
// discord, email) resolves its health from the SAME fixed keystore key the runtime
// uses, NOT from cfg token_ref. The behavioral contract is verified two ways so the
// test fails if any channel regresses to bypassing the shared keystore-name resolver:
//
//  1. Enabled but the keystore key is ABSENT -> every channel reports "missing_secret".
//     (If a channel re-derived from an empty token_ref it would report
//     "missing_token_ref"; if it ignored tokens entirely — the old email path — it
//     would falsely report "configured".)
//  2. Enabled with the SAME fixed key PRESENT -> every channel reports "configured".
func TestChannels_TokenBearingChannelsShareResolverContract(t *testing.T) {
	// The fixed runtime keystore key per channel — the single source the health
	// row must agree with. Hard-coding the channel->key mapping here is the point:
	// it asserts which key each channel is expected to resolve against.
	keyByChannel := map[string]string{
		"telegram": channel.DefaultTelegramTokenKeystoreName,
		"whatsapp": channel.DefaultWhatsAppTokenKeystoreName,
		"discord":  channel.DefaultDiscordTokenKeystoreName,
		"slack":    channel.DefaultSlackBotTokenKeystoreName,
		"email":    mailruntime.SecretEmailPassword,
	}

	newCfg := func() core.Config {
		cfg := core.DefaultConfig()
		// token_ref deliberately left empty everywhere: a channel that still consults
		// token_ref instead of the fixed key would diverge from the verdicts below.
		cfg.Channels.Telegram = &core.TelegramConfig{Enabled: true}
		cfg.Channels.WhatsApp = &core.WhatsAppConfig{Enabled: true}
		cfg.Channels.Discord = &core.DiscordConfig{Enabled: true}
		cfg.Channels.Slack = &core.SlackConfig{Enabled: true, Mode: core.SlackModeBot}
		cfg.Channels.Email = &core.EmailConfig{Enabled: true}
		return cfg
	}

	t.Run("absent_key_reports_missing_secret", func(t *testing.T) {
		ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
			Path:       filepath.Join(t.TempDir(), "ks.enc"),
			Passphrase: "test-passphrase",
		})
		if err != nil {
			t.Fatal(err)
		}
		cfg := newCfg()
		rows := Channels(&cfg, ks)
		for name := range keyByChannel {
			c := channelByName(rows, name)
			if c == nil {
				t.Fatalf("%s channel not present", name)
			}
			if c.Status != "missing_secret" {
				t.Errorf("%s enabled with its keystore key absent must report 'missing_secret' "+
					"(shared resolver contract), got %q (%s)", name, c.Status, c.Detail)
			}
		}
	})

	t.Run("present_key_reports_configured", func(t *testing.T) {
		ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
			Path:       filepath.Join(t.TempDir(), "ks.enc"),
			Passphrase: "test-passphrase",
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range keyByChannel {
			if err := ks.Set(key, "secret-value"); err != nil {
				t.Fatal(err)
			}
		}
		// Slack is the one channel with a second fixed key (the Socket Mode app token).
		if err := ks.Set(channel.DefaultSlackAppTokenKeystoreName, "secret-value"); err != nil {
			t.Fatal(err)
		}
		cfg := newCfg()
		rows := Channels(&cfg, ks)
		for name := range keyByChannel {
			c := channelByName(rows, name)
			if c == nil {
				t.Fatalf("%s channel not present", name)
			}
			if c.Status != "configured" {
				t.Errorf("%s enabled with its fixed keystore key present must report 'configured', "+
					"got %q (%s)", name, c.Status, c.Detail)
			}
		}
	})
}

// TestChannels_SlackNamesTheMissingAppToken pins the two-key Slack contract. The runtime will not
// register Slack without BOTH tokens, so a bot token alone must still read missing_secret, and the
// row must name the app token: an operator told "slack_bot_token is missing" when it is present
// would chase the wrong secret.
func TestChannels_SlackNamesTheMissingAppToken(t *testing.T) {
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "ks.enc"),
		Passphrase: "test-passphrase",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Set(channel.DefaultSlackBotTokenKeystoreName, "xoxb-test"); err != nil {
		t.Fatal(err)
	}
	cfg := core.DefaultConfig()
	cfg.Channels.Slack = &core.SlackConfig{Enabled: true, Mode: core.SlackModeBot}
	c := channelByName(Channels(&cfg, ks), "slack")
	if c == nil {
		t.Fatal("slack channel not present")
	}
	if c.Status != "missing_secret" || c.TokenRef != channel.DefaultSlackAppTokenKeystoreName {
		t.Fatalf("bot token only: want missing_secret naming %q, got %q naming %q",
			channel.DefaultSlackAppTokenKeystoreName, c.Status, c.TokenRef)
	}
}

// TestChannels_SlackPicksTheKeyOfItsMode pins the no-fallback rule. In user mode the runtime
// registers Slack only with slack_user_token, so a bot token in the keystore must not make the row
// read configured: the operator would see a healthy channel that never starts.
func TestChannels_SlackPicksTheKeyOfItsMode(t *testing.T) {
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "ks.enc"),
		Passphrase: "test-passphrase",
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{
		channel.DefaultSlackBotTokenKeystoreName: "xoxb-test",
		channel.DefaultSlackAppTokenKeystoreName: "xapp-test",
	} {
		if err := ks.Set(name, v); err != nil {
			t.Fatal(err)
		}
	}
	cfg := core.DefaultConfig()
	cfg.Channels.Slack = &core.SlackConfig{Enabled: true, Mode: core.SlackModeUser}
	c := channelByName(Channels(&cfg, ks), "slack")
	if c == nil || c.Status != "missing_secret" || c.TokenRef != channel.DefaultSlackUserTokenKeystoreName {
		t.Fatalf("user mode with only a bot token: want missing_secret naming %q, got %+v",
			channel.DefaultSlackUserTokenKeystoreName, c)
	}
	if err := ks.Set(channel.DefaultSlackUserTokenKeystoreName, "xoxp-test"); err != nil {
		t.Fatal(err)
	}
	if c = channelByName(Channels(&cfg, ks), "slack"); c.Status != "configured" {
		t.Fatalf("user mode with user and app tokens: want configured, got %q", c.Status)
	}
}
