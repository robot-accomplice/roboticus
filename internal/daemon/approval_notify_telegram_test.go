package daemon

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"kopos/internal/agent/policy"
	"kopos/internal/channel"
)

type fakeOutboundSender struct {
	mu     sync.Mutex
	sent   []channel.OutboundMessage
	failTo string
}

func (f *fakeOutboundSender) Send(_ context.Context, msg channel.OutboundMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, msg)
	if msg.RecipientID == f.failTo {
		return errors.New("bot api down")
	}
	return nil
}

// Every operator must hear about a waiting request. One failed recipient must not
// silence the others, because the request times out unseen if nobody is told.
func TestTelegramApprovalNotifier_SendsToEveryOperator(t *testing.T) {
	sender := &fakeOutboundSender{failTo: "111"}
	n := telegramApprovalNotifier{sender: sender, recipients: []string{"111", "222"}}

	n.notify(policy.ApprovalRequest{ID: "ap-1", ToolName: "send_email"})

	if len(sender.sent) != 2 {
		t.Fatalf("sends = %d, want 2 (one per operator, even after a failure)", len(sender.sent))
	}
	got := sender.sent[1]
	if got.RecipientID != "222" || got.Platform != "telegram" {
		t.Fatalf("second send = %+v, want recipient 222 on telegram", got)
	}
	for _, want := range []string{"send_email", "ap-1", "/api/approvals/ap-1/approve", "/api/approvals/ap-1/deny"} {
		if !strings.Contains(got.Content, want) {
			t.Errorf("notice %q does not contain %q", got.Content, want)
		}
	}
	if sender.sent[0].IdempotencyKey == sender.sent[1].IdempotencyKey {
		t.Error("two recipients share one idempotency key; the second send could be dropped as a duplicate")
	}
}

// Without a sender or an operator identity there is no recipient, so no notifier is installed.
func TestNewApprovalNotifier_NeedsSenderAndOperator(t *testing.T) {
	if newApprovalNotifier(&fakeOutboundSender{}, nil) != nil {
		t.Error("notifier built with no operator_sender_ids")
	}
	if newApprovalNotifier(nil, []string{"111"}) != nil {
		t.Error("notifier built with no Telegram adapter")
	}
	if newApprovalNotifier(&fakeOutboundSender{}, []string{"111"}) == nil {
		t.Error("no notifier built with a sender and an operator")
	}
}
