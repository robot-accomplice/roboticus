package daemon

import (
	"context"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/core"
)

// recordingAdapter is a fake channel adapter that records the last message it was
// asked to send, so the test can assert the recipient + content.
type recordingAdapter struct {
	platform string
	last     channel.OutboundMessage
	sent     bool
}

func (a *recordingAdapter) PlatformName() string { return a.platform }
func (a *recordingAdapter) Recv(context.Context) (*channel.InboundMessage, error) {
	return nil, nil
}
func (a *recordingAdapter) Send(_ context.Context, msg channel.OutboundMessage) error {
	a.last = msg
	a.sent = true
	return nil
}

func TestTestRecipientFor(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Telegram = &core.TelegramConfig{AllowedChatIDs: []int64{42}}
	cfg.Channels.WhatsApp = &core.WhatsAppConfig{AllowedNumbers: []string{"+15551234567"}}
	cfg.Channels.Email = &core.EmailConfig{FromAddress: "robot@accomplice.ch"}

	cases := map[string]string{"telegram": "42", "whatsapp": "+15551234567", "email": "robot@accomplice.ch"}
	for platform, want := range cases {
		got, err := testRecipientFor(&cfg, platform)
		if err != nil || got != want {
			t.Errorf("testRecipientFor(%s) = %q, %v; want %q", platform, got, err, want)
		}
	}

	// No configured recipient -> specific error, not a guess.
	bare := core.DefaultConfig()
	bare.Channels.Telegram = &core.TelegramConfig{}
	if _, err := testRecipientFor(&bare, "telegram"); err == nil {
		t.Error("telegram with no allowed_chat_ids must error")
	}
	// Unsupported channel -> honest error rather than a wrong target.
	if _, err := testRecipientFor(&cfg, "discord"); err == nil {
		t.Error("discord should report no automatic test target")
	}
}

func TestChannelTestSender_SendsThroughAdapter(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: true, AllowedChatIDs: []int64{42}}

	router := channel.NewRouter(nil)
	adapter := &recordingAdapter{platform: "telegram"}
	router.Register(adapter)

	sender := &channelTestSender{router: router, cfg: &cfg}
	recipient, token, err := sender.SendTestMessage(context.Background(), "telegram")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if recipient != "42" {
		t.Errorf("recipient = %q, want 42", recipient)
	}
	if token == "" {
		t.Error("expected a correlation token")
	}
	if !adapter.sent || adapter.last.RecipientID != "42" || adapter.last.Content != testMessageBody(token) {
		t.Fatalf("adapter did not receive the test message correctly: %+v", adapter.last)
	}
	// The async test must register an awaiting pending test for later correlation.
	pt, ok := router.PendingTests().Snapshot()["telegram"]
	if !ok || pt.Status != channel.TestAwaiting || pt.Token != token {
		t.Fatalf("expected an awaiting pending test for telegram with token %q, got %+v (ok=%v)", token, pt, ok)
	}
}

func TestChannelTestSender_NoAdapterRunning(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: true, AllowedChatIDs: []int64{42}}
	sender := &channelTestSender{router: channel.NewRouter(nil), cfg: &cfg}
	if _, _, err := sender.SendTestMessage(context.Background(), "telegram"); err == nil {
		t.Error("expected an error when no adapter is registered")
	}
}
