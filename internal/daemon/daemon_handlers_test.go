package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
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

type daemonStubRunner struct {
	inputs []pipeline.Input
	result string
	err    error
	onRun  func()
}

func (r *daemonStubRunner) Run(_ context.Context, _ pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
	r.inputs = append(r.inputs, input)
	if r.onRun != nil {
		r.onRun()
	}
	if r.err != nil {
		return nil, r.err
	}
	return &pipeline.Outcome{SessionID: "s1", Content: r.result}, nil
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
	if !strings.Contains(raw, "couldn't get an answer we were confident") {
		t.Fatalf("raw_content = %q, want plain platform-voice guard fallback", raw)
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

func TestHandleInbound_TelegramDeliversPipelineFinalContent(t *testing.T) {
	router := channel.NewRouter(channel.NewDeliveryQueue(nil))
	adapter := &terminalFailureAdapter{}
	router.Register(adapter)
	runner := &daemonStubRunner{
		result: "I could not retrieve route-specific details from the link, so I cannot make a grounded recommendation about this motorcycle ride yet. Check weather, daylight, road closures, and high passes before deciding.",
	}
	cfg := core.DefaultConfig()
	// The allowlist is CONFIGURED here, and chat 111 is in it. This assertion used to
	// pass with no allowlist at all, because the daemon's isSenderAllowed returned true
	// unconditionally and its caller hardcoded AllowlistConfigured:true -- so the claim
	// read as allowlisted for every sender on every channel. Configuring it makes the
	// assertion below mean what it says.
	cfg.Channels.Telegram = &core.TelegramConfig{AllowedChatIDs: []int64{111}}
	d := &Daemon{
		cfg:            &cfg,
		pipe:           runner,
		router:         router,
		inboundDeduper: &daemonStubDeduper{},
	}

	d.handleInbound(context.Background(), channel.InboundMessage{
		ID:       "msg-1",
		Platform: "telegram",
		SenderID: "99",
		ChatID:   "111",
		Content:  "I'm thinking about taking this trip on my motorcycle at some point today: https://maps.app.goo.gl/8jfsTisSnqoueth68\n\nwhat do you think?",
	})

	if len(runner.inputs) != 1 {
		t.Fatalf("pipeline inputs = %d, want 1", len(runner.inputs))
	}
	input := runner.inputs[0]
	if input.Platform != "telegram" || input.ChatID != "111" || input.SenderID != "99" {
		t.Fatalf("unexpected pipeline input: %+v", input)
	}
	if input.Claim == nil || !input.Claim.SenderInAllowlist || !input.Claim.AllowlistConfigured {
		t.Fatalf("pipeline input missing trusted Telegram claim: %+v", input.Claim)
	}
	if len(adapter.sent) != 1 {
		t.Fatalf("sent messages = %d, want 1", len(adapter.sent))
	}
	got := adapter.sent[0]
	if got.Platform != "telegram" || got.RecipientID != "111" {
		t.Fatalf("unexpected outbound message: %+v", got)
	}
	raw, ok := got.Metadata["raw_content"].(string)
	if !ok {
		t.Fatalf("raw_content metadata missing: %#v", got.Metadata)
	}
	for _, want := range []string{"could not retrieve route-specific details", "motorcycle", "road closures"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("raw_content missing %q: %q", want, raw)
		}
	}
	for _, forbidden := range []string{"Observed web evidence", "apis.google.com", "HTTP/1.1 200 OK"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("Telegram delivery leaked transport-only evidence %q: %q", forbidden, raw)
		}
	}
}

func TestClaimInboundForProcessing_DeduplicatesStableChannelMessage(t *testing.T) {
	d := &Daemon{inboundDeduper: &daemonStubDeduper{}}
	msg := channel.InboundMessage{ID: "msg-1", Platform: "telegram", ChatID: "chat-1"}

	if !d.claimInboundForProcessing(context.Background(), msg) {
		t.Fatal("first claim should be processable")
	}
	if d.claimInboundForProcessing(context.Background(), msg) {
		t.Fatal("second claim should be a skipped duplicate")
	}
}

// erroringDeduper models a dedup claim that cannot be RECORDED — e.g. the
// inbound INSERT loses the single WAL writer to a maintenance lock storm and
// fails with SQLITE_BUSY (recorded 2026-06-11: Telegram messages 11911/11913
// were both eaten this way).
type erroringDeduper struct{ err error }

func (e *erroringDeduper) ClaimInboundMessage(_ context.Context, _, _, _ string) (bool, error) {
	return false, e.err
}

// A claim that fails to record must FAIL OPEN — process the message rather than
// drop the user's input. The dedup guard exists to suppress genuine duplicates,
// not to gate intake on a transient DB write succeeding. A rare double-process
// is acceptable; a silently lost user message is not.
func TestClaimInboundForProcessing_FailsOpenWhenClaimCannotBeRecorded(t *testing.T) {
	d := &Daemon{inboundDeduper: &erroringDeduper{err: errors.New("database is locked (5) (SQLITE_BUSY)")}}
	msg := channel.InboundMessage{ID: "msg-11911", Platform: "telegram", ChatID: "chat-1"}

	if !d.claimInboundForProcessing(context.Background(), msg) {
		t.Fatal("a claim that cannot be recorded must fail open (process), not drop the message")
	}
}

type typingRecordingAdapter struct {
	mu           sync.Mutex
	sent         []channel.OutboundMessage
	typingCalls  int
	typingSignal chan struct{}
	events       []string
}

func (a *typingRecordingAdapter) PlatformName() string { return "telegram" }

func (a *typingRecordingAdapter) Recv(ctx context.Context) (*channel.InboundMessage, error) {
	return nil, nil
}

func (a *typingRecordingAdapter) Send(ctx context.Context, msg channel.OutboundMessage) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sent = append(a.sent, msg)
	a.events = append(a.events, "send")
	return nil
}

func (a *typingRecordingAdapter) SendTyping(ctx context.Context, chatID string) {
	a.mu.Lock()
	a.typingCalls++
	a.events = append(a.events, "typing")
	sig := a.typingSignal
	a.typingSignal = nil
	a.mu.Unlock()
	if sig != nil {
		close(sig)
	}
}

func TestHandleInbound_TerminalFailurePathStopsTypingBeforeReply(t *testing.T) {
	router := channel.NewRouter(channel.NewDeliveryQueue(nil))
	typingSeen := make(chan struct{})
	adapter := &typingRecordingAdapter{typingSignal: typingSeen}
	router.Register(adapter)

	terminalErr := core.WrapError(
		core.ErrLLM,
		"inference failed",
		fmt.Errorf("%w: after bounded retries, last reason: internal detail", core.ErrGuardExhausted),
	)
	runner := &daemonStubRunner{
		err: terminalErr,
		onRun: func() {
			select {
			case <-typingSeen:
			case <-time.After(2 * time.Second):
				t.Error("expected typing indicator to start while pipeline runs")
			}
		},
	}

	cfg := core.DefaultConfig()
	cfg.Channels.Telegram = &core.TelegramConfig{AllowedChatIDs: []int64{111}}
	d := &Daemon{
		cfg:            &cfg,
		pipe:           runner,
		router:         router,
		inboundDeduper: &daemonStubDeduper{},
	}

	d.handleInbound(context.Background(), channel.InboundMessage{
		ID:       "msg-fail-1",
		Platform: "telegram",
		SenderID: "99",
		ChatID:   "111",
		Content:  "check status",
	})

	adapter.mu.Lock()
	defer adapter.mu.Unlock()
	if adapter.typingCalls == 0 {
		t.Fatal("expected at least one typing indicator call during pipeline execution")
	}
	if len(adapter.sent) != 1 {
		t.Fatalf("sent messages = %d, want 1 terminal failure reply", len(adapter.sent))
	}
	if len(adapter.events) < 2 || adapter.events[0] != "typing" || adapter.events[len(adapter.events)-1] != "send" {
		t.Fatalf("unexpected event order %v, want typing before final failure reply", adapter.events)
	}
	raw, ok := adapter.sent[0].Metadata["raw_content"].(string)
	if !ok {
		t.Fatalf("raw_content metadata missing: %#v", adapter.sent[0].Metadata)
	}
	want := pipeline.UserVisibleFailureMessage(terminalErr)
	if raw != want {
		t.Fatalf("failure reply = %q, want UserVisibleFailureMessage %q", raw, want)
	}
}

// The approval path treats a message with role "user" as the operator's own words only
// when the chat holds one sender. A chat whose kind the channel does not report must read
// as shared: a wrong "private" would let another member's text approve a gated call.
func TestInboundIsSharedChat(t *testing.T) {
	cases := map[string]struct {
		metadata map[string]any
		want     bool
	}{
		"group":       {map[string]any{"is_group": true}, true},
		"private":     {map[string]any{"is_group": false}, false},
		"no metadata": {nil, true},
		"key missing": {map[string]any{"chat_type": "private"}, true},
		"wrong type":  {map[string]any{"is_group": "true"}, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := inboundIsSharedChat(channel.InboundMessage{Metadata: c.metadata})
			if got != c.want {
				t.Fatalf("inboundIsSharedChat = %v, want %v", got, c.want)
			}
		})
	}
}

func TestMarkForwardedParts(t *testing.T) {
	notForwarded := channel.InboundMessage{Metadata: map[string]any{"is_group": false}}
	if got := markForwardedParts(notForwarded, "run it", nil); got != nil {
		t.Fatalf("parts = %v, want nil when the message is not forwarded", got)
	}

	forwarded := channel.InboundMessage{Metadata: map[string]any{"is_forwarded": true}}
	plain := markForwardedParts(forwarded, "run it", nil)
	if len(plain) != 1 || plain[0].Provenance != llm.ProvenanceForwarded || plain[0].Text != "run it" {
		t.Fatalf("plain forwarded text = %#v, want one text part marked forwarded", plain)
	}

	existing := []llm.ContentPart{
		{Type: llm.ContentPartText, Text: "note"},
		{Type: llm.ContentPartImageURL, URL: "https://example.com/a.jpg", Provenance: llm.ProvenanceUserSupplied},
	}
	marked := markForwardedParts(forwarded, "note", existing)
	for i, part := range marked {
		if part.Provenance != llm.ProvenanceForwarded {
			t.Fatalf("part %d provenance = %q, want forwarded", i, part.Provenance)
		}
	}
	if existing[1].Provenance != llm.ProvenanceUserSupplied {
		t.Fatal("mutated the caller's slice")
	}

	// THE CASE THE OLD RULE MISSED. A forwarded screenshot with no caption has media parts and
	// nothing else. mediaingress.Prepare stamps every one of them user_supplied, so a rule that
	// filled only the empty ones marked nothing, and instructionNotWrittenByOperator read the
	// message as the operator's own. The instruction is the text inside the image.
	noCaption := markForwardedParts(forwarded, "", []llm.ContentPart{
		{Type: llm.ContentPartImageURL, URL: "https://example.com/a.jpg", Provenance: llm.ProvenanceUserSupplied},
	})
	if len(noCaption) != 1 || noCaption[0].Provenance != llm.ProvenanceForwarded {
		t.Fatalf("captionless forwarded media = %#v, want the part marked forwarded", noCaption)
	}
}
