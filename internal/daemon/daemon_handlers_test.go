package daemon

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/core"
)

type terminalFailureAdapter struct {
	sent []channel.OutboundMessage
}

func (a *terminalFailureAdapter) PlatformName() string { return "telegram" }

func (a *terminalFailureAdapter) Recv(ctx context.Context) (*channel.InboundMessage, error) {
	return nil, nil
}

func (a *terminalFailureAdapter) Send(ctx context.Context, msg channel.OutboundMessage) error {
	a.sent = append(a.sent, msg)
	return nil
}

func TestSendPipelineFailureReply_EmitsTerminalMessage(t *testing.T) {
	router := channel.NewRouter(channel.NewDeliveryQueue(nil))
	adapter := &terminalFailureAdapter{}
	router.Register(adapter)
	d := &Daemon{router: router}

	err := core.WrapError(
		core.ErrLLM,
		"inference failed",
		fmt.Errorf("%w: after bounded retries, last reason: scheduler inventory follow-up introduced identifiers not present in observed prior inventory", core.ErrGuardExhausted),
	)

	d.sendPipelineFailureReply(context.Background(), channel.InboundMessage{
		Platform: "telegram",
		ChatID:   "chat-1",
	}, err)

	if len(adapter.sent) != 1 {
		t.Fatalf("sent messages = %d, want 1", len(adapter.sent))
	}
	got := adapter.sent[0]
	if got.RecipientID != "chat-1" {
		t.Fatalf("recipient = %q, want chat-1", got.RecipientID)
	}
	raw, ok := got.Metadata["raw_content"].(string)
	if !ok {
		t.Fatalf("raw_content metadata missing: %#v", got.Metadata)
	}
	if !strings.HasPrefix(raw, "Error:") || !strings.Contains(raw, "could not be verified safely") {
		t.Fatalf("raw_content = %q, want framework-originated guard fallback", raw)
	}
	for _, leaked := range []string{
		"guard retries exhausted",
		"scheduler inventory follow-up",
		"bounded retries",
	} {
		if strings.Contains(raw, leaked) {
			t.Fatalf("raw_content leaked raw failure detail %q: %q", leaked, raw)
		}
	}
}
