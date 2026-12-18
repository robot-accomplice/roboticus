package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeChannelSender struct {
	registered                                    []string
	err                                           error
	gotPlatform, gotRecipient, gotContent, gotKey string
	calls                                         int
}

func (f *fakeChannelSender) SendOnChannel(_ context.Context, platform, recipientID, content, key string) error {
	f.calls++
	f.gotPlatform, f.gotRecipient, f.gotContent, f.gotKey = platform, recipientID, content, key
	return f.err
}

func (f *fakeChannelSender) RegisteredChannels() []string { return f.registered }

// A message the agent starts speaks for the principal, so it runs only after a person clears
// it. The loop leaves ConsentConfirmed false when approvals are disabled, so this is the case
// that would otherwise let the agent message someone with no human decision at all.
func TestChannelSend_RefusesWithoutConfirmedApproval(t *testing.T) {
	for _, tc := range []struct {
		name string
		tctx *Context
	}{
		{"nil context", nil},
		{"consent not confirmed", &Context{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeChannelSender{registered: []string{"telegram"}}
			tool := &ChannelSendTool{f}
			res, err := tool.Execute(context.Background(), `{"platform":"telegram","recipient_id":"1","text":"hi"}`, tc.tctx)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Outcome != OutcomeFailed {
				t.Errorf("outcome = %v, want failed", res.Outcome)
			}
			if f.calls != 0 {
				t.Errorf("sent %d messages; a refused call must send none", f.calls)
			}
		})
	}
}

func TestChannelSend_SendsThroughTheSender(t *testing.T) {
	f := &fakeChannelSender{registered: []string{"telegram", "slack"}}
	tool := &ChannelSendTool{f}
	res, err := tool.Execute(context.Background(), `{"platform":"Telegram","recipient_id":" 123 ","text":" hello "}`, approved)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Outcome != OutcomeSuccess {
		t.Fatalf("outcome = %v (%s), want success", res.Outcome, res.Output)
	}
	if f.gotPlatform != "telegram" || f.gotRecipient != "123" || f.gotContent != "hello" {
		t.Errorf("sent (%q,%q,%q), want (telegram,123,hello)", f.gotPlatform, f.gotRecipient, f.gotContent)
	}
	// The RCA record must name the platform, the recipient and the key, so a message can be
	// found on the platform and in the delivery queue and tied back to this call (Rule 13).
	var rec channelSendRecord
	if err := json.Unmarshal(res.Metadata, &rec); err != nil {
		t.Fatalf("decode metadata: %v", err)
	}
	if rec.Platform != "telegram" || rec.RecipientID != "123" || rec.IdempotencyKey != f.gotKey || rec.Chars != 5 {
		t.Errorf("record = %+v, want the sent platform, recipient, key and 5 chars", rec)
	}
}

// The key identifies the LOGICAL message, because recovery can re-queue a row after a send
// that already reached the platform. Two different texts to one recipient are two messages.
func TestChannelSendKey_CoversDestinationAndContent(t *testing.T) {
	a := channelSendKey("telegram", "1", "hello")
	if b := channelSendKey("telegram", "1", "hello"); a != b {
		t.Errorf("same message gave two keys: %s, %s", a, b)
	}
	for _, other := range []string{
		channelSendKey("whatsapp", "1", "hello"),
		channelSendKey("telegram", "2", "hello"),
		channelSendKey("telegram", "1", "goodbye"),
	} {
		if other == a {
			t.Errorf("different message reused key %s", a)
		}
	}
}

// Every excluded channel has its own tool or is not a chat at all. Sending here would be a
// second path to a decision another tool already owns.
func TestChannelSend_RefusesExcludedChannels(t *testing.T) {
	for platform := range channelSendExcluded {
		f := &fakeChannelSender{registered: []string{platform}}
		tool := &ChannelSendTool{f}
		res, _ := tool.Execute(context.Background(),
			`{"platform":"`+platform+`","recipient_id":"1","text":"hi"}`, approved)
		if res.Outcome != OutcomeFailed {
			t.Errorf("%s: outcome = %v, want failed", platform, res.Outcome)
		}
		if f.calls != 0 {
			t.Errorf("%s: sent a message on an excluded channel", platform)
		}
	}
}

func TestChannelSend_UnregisteredChannelNamesTheOnesThatExist(t *testing.T) {
	f := &fakeChannelSender{registered: []string{"telegram", "slack", "whatsapp"}}
	tool := &ChannelSendTool{f}
	res, _ := tool.Execute(context.Background(), `{"platform":"discord","recipient_id":"1","text":"hi"}`, approved)
	if res.Outcome != OutcomeFailed {
		t.Fatalf("outcome = %v, want failed", res.Outcome)
	}
	if !strings.Contains(res.Output, "telegram") || !strings.Contains(res.Output, "whatsapp") {
		t.Errorf("output does not list the sendable channels: %s", res.Output)
	}
	// Excluded channels are not offered as an alternative: slack has its own tool.
	if strings.Contains(res.Output, "slack") {
		t.Errorf("output offers an excluded channel: %s", res.Output)
	}
}

func TestChannelSend_ReportsASendFailure(t *testing.T) {
	f := &fakeChannelSender{registered: []string{"telegram"}, err: errors.New("chat not found")}
	tool := &ChannelSendTool{f}
	res, err := tool.Execute(context.Background(), `{"platform":"telegram","recipient_id":"1","text":"hi"}`, approved)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Outcome != OutcomeFailed {
		t.Errorf("outcome = %v, want OutcomeFailed", res.Outcome)
	}
	// The platform error holds the API's HTTP response body verbatim. It is remote content and
	// this tool is not marked as returning third-party text, so it must never reach the model.
	if strings.Contains(res.Output, "chat not found") {
		t.Errorf("output = %q; it renders the raw platform error to the model", res.Output)
	}
	if !strings.Contains(res.Output, channelSendKey("telegram", "1", "hi")) {
		t.Errorf("output = %q, want the idempotency key so the operator can find the logged cause", res.Output)
	}
}

func TestChannelSend_RequiresEveryField(t *testing.T) {
	for _, params := range []string{
		`{"platform":"","recipient_id":"1","text":"hi"}`,
		`{"platform":"telegram","recipient_id":"","text":"hi"}`,
		`{"platform":"telegram","recipient_id":"1","text":"  "}`,
	} {
		f := &fakeChannelSender{registered: []string{"telegram"}}
		tool := &ChannelSendTool{f}
		res, _ := tool.Execute(context.Background(), params, approved)
		if res.Outcome != OutcomeFailed || f.calls != 0 {
			t.Errorf("%s: outcome = %v, calls = %d; want a refusal and no send", params, res.Outcome, f.calls)
		}
	}
}

// channel_send writes; it never reads. A tool that returns another person's words must be in
// thirdPartyTextTools, and this test fails the day a read path is added without that entry.
func TestChannelSend_IsAWriteAndNotThirdPartyText(t *testing.T) {
	if got := OperationClassForName(ToolChannelSend); got != OperationDataWrite {
		t.Errorf("operation = %v, want OperationDataWrite", got)
	}
	if ReturnsThirdPartyText(ToolChannelSend) {
		t.Errorf("%s is marked as returning third-party text; it has no read path", ToolChannelSend)
	}
}

func TestChannelSend_AcceptsCommonArgumentAliases(t *testing.T) {
	f := &fakeChannelSender{registered: []string{"telegram", "whatsapp"}}
	tool := &ChannelSendTool{f}

	res, err := tool.Execute(context.Background(), `{"channel":"whatsapp","recipient":"+14153099567","content":"Hello there"}`, approved)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Outcome != OutcomeSuccess || f.calls != 1 || f.gotPlatform != "whatsapp" || f.gotRecipient != "+14153099567" || f.gotContent != "Hello there" {
		t.Fatalf("alias execute mismatch: outcome=%v calls=%d platform=%q recipient=%q content=%q", res.Outcome, f.calls, f.gotPlatform, f.gotRecipient, f.gotContent)
	}

	q := tool.ApprovalQuestion(`{"platform":"telegram","recipient_id":"123","message":"Late checkout confirmed"}`, "telegram:999")
	if !strings.Contains(q, "Late checkout confirmed") || !strings.Contains(q, "Telegram") {
		t.Fatalf("ApprovalQuestion with message alias = %q", q)
	}
}
