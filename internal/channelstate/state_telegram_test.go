package channelstate

import (
	"path/filepath"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/keystore"
)

// TestChannels_TelegramTokenFromDefaultKeystoreName pins #17: telegram's runtime token
// lives in the keystore under the daemon's fixed default name (token_ref is not consulted),
// so an enabled telegram channel with that key present must report "configured", not a
// false "missing_token_ref" — the symptom triage observed while telegram was working.
func TestChannels_TelegramTokenFromDefaultKeystoreName(t *testing.T) {
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "ks.enc"),
		Passphrase: "test-passphrase",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Set(channel.DefaultTelegramTokenKeystoreName, "bot-token-123"); err != nil {
		t.Fatal(err)
	}

	cfg := core.DefaultConfig()
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: true} // token_ref deliberately empty

	var tg *Channel
	for _, c := range Channels(&cfg, ks) {
		if c.Name == "telegram" {
			cc := c
			tg = &cc
		}
	}
	if tg == nil {
		t.Fatal("telegram channel not present")
	}
	if tg.Status != "configured" {
		t.Fatalf("telegram with its token in the default keystore key must be 'configured', got %q (%s)", tg.Status, tg.Detail)
	}
}
