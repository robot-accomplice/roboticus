package daemon

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/core"
)

type daemonStubDeduper struct {
	seen map[string]bool
}

func (d *daemonStubDeduper) ClaimInboundMessage(_ context.Context, platform, chatID, messageID string) (bool, error) {
	if d.seen == nil {
		d.seen = map[string]bool{}
	}
	key := platform + "/" + chatID + "/" + messageID
	if d.seen[key] {
		return false, nil
	}
	d.seen[key] = true
	return true, nil
}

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

func TestClaimInboundForProcessing_DeduplicatesStableChannelMessage(t *testing.T) {
	d := &Daemon{inboundDeduper: &daemonStubDeduper{}}
	msg := channel.InboundMessage{ID: "msg-1", Platform: "telegram", ChatID: "chat-1"}

	first, err := d.claimInboundForProcessing(context.Background(), msg)
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if !first {
		t.Fatal("first claim should be processable")
	}

	second, err := d.claimInboundForProcessing(context.Background(), msg)
	if err != nil {
		t.Fatalf("second claim: %v", err)
	}
	if second {
		t.Fatal("second claim should be duplicate")
	}
}

func TestHandleInbound_TerminalFailurePathStopsTypingBeforeReply(t *testing.T) {
	source, err := os.ReadFile("daemon_handlers.go")
	if err != nil {
		t.Fatalf("read daemon_handlers.go: %v", err)
	}
	text := string(source)

	runIdx := strings.Index(text, "result, err := pipeline.RunPipeline")
	closeIdx := strings.Index(text[runIdx:], "close(typingDone)")
	if closeIdx >= 0 {
		closeIdx += runIdx
	}
	errIdx := strings.Index(text[closeIdx:], "if err != nil {")
	if errIdx >= 0 {
		errIdx += closeIdx
	}
	replyIdx := strings.Index(text[errIdx:], "d.sendPipelineFailureReply(ctx, msg, err)")
	if replyIdx >= 0 {
		replyIdx += errIdx
	}
	presenterIdx := strings.Index(text, "pipeline.UserVisibleFailureMessage(err)")

	for name, idx := range map[string]int{
		"pipeline.RunPipeline":           runIdx,
		"close(typingDone)":              closeIdx,
		"if err != nil":                  errIdx,
		"sendPipelineFailureReply":       replyIdx,
		"UserVisibleFailureMessage(err)": presenterIdx,
	} {
		if idx < 0 {
			t.Fatalf("%s not found in daemon handler source", name)
		}
	}
	if runIdx >= closeIdx || closeIdx >= errIdx || errIdx >= replyIdx {
		t.Fatalf("terminal failure path order = run:%d close:%d err:%d reply:%d, want run -> close typing -> error branch -> reply",
			runIdx, closeIdx, errIdx, replyIdx)
	}
}
