package workspacestate

import (
	"context"
	"errors"
	"testing"

	"roboticus/internal/core"
)

type fakeSender struct {
	recipient string
	token     string
	err       error
	called    bool
	cancelled string
}

func (f *fakeSender) SendTestMessage(_ context.Context, _ string) (string, string, error) {
	f.called = true
	return f.recipient, f.token, f.err
}

func (f *fakeSender) CancelTest(platform string) bool {
	f.cancelled = platform
	return true
}

func enabledTelegramCfg() *core.Config {
	cfg := core.DefaultConfig()
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: true, AllowedChatIDs: []int64{123}}
	return &cfg
}

// TestTestChannelLive_SendsWhenEnabled proves the Test button does a real ASYNC
// send: an enabled channel + a live sender yields Sent=true, the targeted
// recipient, and Awaiting=true with the correlation token surfaced so the
// dashboard can show "waiting for your reply" instead of blocking.
func TestTestChannelLive_SendsWhenEnabled(t *testing.T) {
	sender := &fakeSender{recipient: "123", token: "abcd1234"}
	probe, err := TestChannelLive(context.Background(), enabledTelegramCfg(), sender, "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if !sender.called {
		t.Error("a live send should have been attempted")
	}
	if !probe.Sent || probe.Recipient != "123" {
		t.Fatalf("expected Sent=true recipient=123, got %+v", probe)
	}
	if !probe.Awaiting || probe.Token != "abcd1234" {
		t.Fatalf("expected Awaiting=true token=abcd1234, got %+v", probe)
	}
}

// TestTestChannelLive_SendFailureReportedInBand proves a send failure is surfaced to
// the user (Sent=false + Note) rather than turned into a request error.
func TestTestChannelLive_SendFailureReportedInBand(t *testing.T) {
	sender := &fakeSender{err: errors.New("401 unauthorized")}
	probe, err := TestChannelLive(context.Background(), enabledTelegramCfg(), sender, "telegram")
	if err != nil {
		t.Fatalf("send failure must not be a request error: %v", err)
	}
	if probe.Sent {
		t.Error("Sent must be false on send failure")
	}
	if probe.Note == "" || !contains(probe.Note, "401 unauthorized") {
		t.Errorf("note should carry the failure reason, got %q", probe.Note)
	}
}

// TestTestChannelLive_DisabledChannelDoesNotSend confirms a disabled channel reports
// status without attempting a send.
func TestTestChannelLive_DisabledChannelDoesNotSend(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: false}
	sender := &fakeSender{recipient: "123"}
	probe, err := TestChannelLive(context.Background(), &cfg, sender, "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if sender.called {
		t.Error("must not send through a disabled channel")
	}
	if probe.Sent {
		t.Error("disabled channel must not report Sent")
	}
}

// TestTestChannelLive_NilSenderFallsBackToProbe confirms the config-probe fallback
// (e.g. outside the daemon) reports status with an explanatory note, no send.
func TestTestChannelLive_NilSenderFallsBackToProbe(t *testing.T) {
	probe, err := TestChannelLive(context.Background(), enabledTelegramCfg(), nil, "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if probe.Sent {
		t.Error("nil sender must not report Sent")
	}
	if !probe.Enabled || probe.Note == "" {
		t.Errorf("expected enabled probe with a note, got %+v", probe)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
