package daemon

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/tools"
	"roboticus/internal/channel"
)

// fakeAdapter stands in for a registered channel. Only its name is read.
type fakeAdapter struct{ name string }

func (f fakeAdapter) PlatformName() string                                  { return f.name }
func (f fakeAdapter) Recv(context.Context) (*channel.InboundMessage, error) { return nil, nil }
func (f fakeAdapter) Send(context.Context, channel.OutboundMessage) error   { return nil }

type fakeRouter struct {
	mu       sync.Mutex
	adapters map[string]channel.Adapter
	sent     []channel.OutboundMessage
	failTo   string
}

func newFakeRouter(platforms ...string) *fakeRouter {
	r := &fakeRouter{adapters: map[string]channel.Adapter{}}
	for _, p := range platforms {
		r.adapters[p] = fakeAdapter{name: p}
	}
	return r
}

func (r *fakeRouter) Adapters() map[string]channel.Adapter { return r.adapters }

func (r *fakeRouter) SendTo(_ context.Context, platform string, msg channel.OutboundMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	msg.Platform = platform
	r.sent = append(r.sent, msg)
	if msg.RecipientID == r.failTo {
		return errors.New("channel down")
	}
	return nil
}

// stranger is a requester who is a real person on a chat channel and is NOT an operator. Most
// tests need one, because a request with no requester at all now reaches nobody: the notice goes
// to a person in a conversation, and a transport is not a person.
func stranger(id, tool string) policy.ApprovalRequest {
	return policy.ApprovalRequest{
		ID: id, ToolName: tool,
		RequesterPlatform: "telegram", RequesterSenderID: "666",
	}
}

// rawNoticeText returns the unformatted notice an outbound message carries. Content is the
// platform's own markup, so a test that reads what the notice SAYS must read raw_content.
func rawNoticeText(t *testing.T, msg channel.OutboundMessage) string {
	t.Helper()
	raw, ok := msg.Metadata["raw_content"].(string)
	if !ok {
		t.Fatalf("outbound message carries no raw_content: %+v", msg)
	}
	return raw
}

// A qualified id names its own channel. This is the KOP-416 defect: a notice for a turn on any
// channel used to be addressed to Telegram, so the operator never saw it and the request ran out
// its timeout in silence.
func TestApprovalNotifier_QualifiedIDRoutesToItsOwnPlatform(t *testing.T) {
	r := newFakeRouter("telegram", "discord")
	n := approvalNotifier{router: r, operatorIDs: []string{"discord:12345"}}

	n.notify(stranger("ap-1", "send_email"))

	if len(r.sent) != 1 {
		t.Fatalf("sends = %d, want 1 (only the named platform)", len(r.sent))
	}
	if r.sent[0].Platform != "discord" || r.sent[0].RecipientID != "12345" {
		t.Fatalf("send = %+v, want recipient 12345 on discord", r.sent[0])
	}
}

// A BARE id IS NOT AN ADDRESS, so it cannot receive an unsolicited notice.
//
// This test used to assert the opposite: one notice per registered adapter. Measured on loyd
// 2026-11-23, that produced EIGHT notices for one approval and two operator ids. Two arrived. Two
// bounced from Gmail with 553 "the recipient address <1000000001> is not a valid RFC 5321
// address". One bounced from Telegram with 400 "chat not found". Three logged success for ids that
// cannot have matched anything.
//
// channel.Adapter has PlatformName, Recv and Send, and no membership test, so nothing can work out
// which platform owns a bare id. A bare entry still grants operator AUTHORITY, and an operator who
// asks in their own chat is still asked back there (see the chat test below). It just cannot be
// written to out of the blue.
func TestApprovalNotifier_BareIDIsNotAnAddress(t *testing.T) {
	r := newFakeRouter("telegram", "discord")
	n := approvalNotifier{router: r, operatorIDs: []string{"777"}}

	req := stranger("ap-2", "shell")
	if err := n.CanReachOperator(policy.Requester{
		SenderID: req.RequesterSenderID, Platform: req.RequesterPlatform,
	}); err == nil {
		t.Fatal("a bare operator id reported itself reachable; the fan-out is back")
	}

	n.notify(req)
	if len(r.sent) != 0 {
		t.Fatalf("sends = %d, want 0; a bare id was guessed onto a platform: %+v", len(r.sent), r.sent)
	}
}

// One dead channel must not silence the others. The request times out unseen if nobody is told.
func TestApprovalNotifier_OneFailureDoesNotStopTheRest(t *testing.T) {
	r := newFakeRouter("telegram", "discord")
	r.failTo = "777"
	n := approvalNotifier{router: r, operatorIDs: []string{"telegram:777", "discord:777"}}

	n.notify(stranger("ap-3", "shell"))

	if len(r.sent) != 2 {
		t.Fatalf("sends = %d, want 2 even after the first fails", len(r.sent))
	}
}

// The notice goes to the OPERATOR, never back to the requester. The requester may be any external
// sender.
func TestApprovalNotifier_NeverAddressesTheRequester(t *testing.T) {
	r := newFakeRouter("telegram")
	n := approvalNotifier{router: r, operatorIDs: []string{"telegram:999"}}

	n.notify(stranger("ap-4", "shell"))

	if len(r.sent) != 1 {
		t.Fatalf("sends = %d, want 1", len(r.sent))
	}
	if r.sent[0].RecipientID == "666" {
		t.Fatal("the notice was addressed to the requester, not the operator")
	}
}

// CanReachOperator must NAME the reason. The manager denies the request on a non-nil error, and a
// denial that says only "undeliverable" leaves the operator with nothing to fix.
func TestApprovalNotifier_CanReachOperatorNamesTheReason(t *testing.T) {
	person := policy.Requester{Platform: "telegram", SenderID: "666"}

	noOperator := approvalNotifier{router: newFakeRouter("telegram")}
	err := noOperator.CanReachOperator(person)
	if err == nil || !strings.Contains(err.Error(), "operator_sender_ids") {
		t.Fatalf("empty operator ids: err = %v, want one naming operator_sender_ids", err)
	}

	wrongPlatform := approvalNotifier{router: newFakeRouter("telegram"), operatorIDs: []string{"discord:1"}}
	err = wrongPlatform.CanReachOperator(person)
	if err == nil || !strings.Contains(err.Error(), "telegram") {
		t.Fatalf("unregistered platform: err = %v, want one naming the registered platforms", err)
	}

	ok := approvalNotifier{router: newFakeRouter("telegram"), operatorIDs: []string{"telegram:1"}}
	if err := ok.CanReachOperator(person); err != nil {
		t.Fatalf("reachable operator reported unreachable: %v", err)
	}
}

// A CALL FROM A TRANSPORT HAS NOBODY IN IT TO ASK.
//
// Every approval notice Jonathan received on 2026-11-23 came from an HTTP API session. He had made
// no call, and the question named a request id and a tool he had not run. One of them ran the full
// 900-second timeout before it expired.
//
// The gate asks this question BEFORE it parks the request, and a non-nil error denies the call at
// once with a named reason. So the API call is refused in the turn that made it, and no person is
// interrupted about a call they did not make.
func TestApprovalNotifier_ACallFromATransportReachesNobody(t *testing.T) {
	r := newFakeRouter("telegram", "slack")
	n := approvalNotifier{router: r, operatorIDs: []string{"telegram:1000000001"}}

	err := n.CanReachOperator(policy.Requester{Platform: "api", SenderID: "api"})
	if err == nil {
		t.Fatal("an API-origin call reported an operator reachable; it would park for the full timeout")
	}
	if !strings.Contains(err.Error(), "api") {
		t.Errorf("the refusal does not name where the call came from: %v", err)
	}

	n.notify(policy.ApprovalRequest{
		ID: "ap-api", ToolName: "channel_send",
		RequesterPlatform: "api", RequesterSenderID: "api",
	})
	if len(r.sent) != 0 {
		t.Fatalf("sends = %d, want 0; a person was asked about a call they did not make: %+v", len(r.sent), r.sent)
	}
}

// THE FOUR THINGS A CHAT BUBBLE MUST NOT HOLD (Jon, 2026-11-23): the word API, JSON, a request
// id, and an instruction to go somewhere else to answer. The question names the call and its
// arguments in plain lines, and the reader answers where they are.
func TestApprovalQuestionText_IsReadableByAPerson(t *testing.T) {
	text := approvalQuestionText(policy.ApprovalRequest{
		ID: "sess-a:call-1", ToolName: "channel_send",
		ToolInput: `{"platform":"telegram","recipient_id":"1000000001","text":"Loyd is live."}`,
		TimeoutAt: time.Now().Add(15 * time.Minute),
	}, nil, "")
	for _, want := range []string{"channel_send", "Platform: telegram", "Recipient: 1000000001", "Text: Loyd is live.", "Reply yes"} {
		if !strings.Contains(text, want) {
			t.Errorf("question %q does not contain %q", text, want)
		}
	}
	for _, unwanted := range []string{"sess-a:call-1", "{", `"platform"`, "API", "api:", "Request id", "approvals view", "POST "} {
		if strings.Contains(text, unwanted) {
			t.Errorf("question %q still contains %q", text, unwanted)
		}
	}
}

// A GATED TOOL DESCRIBES ITS OWN CALL.
//
// The generic render can only print the argument names the schema uses, so it produces
// "Before I run channel_send: / Platform: telegram / Recipient: 1000000001 / Text: ...". Those are
// the machine's words. A tool that implements ApprovalDescriber replaces them with a sentence, and
// it says "you" when the recipient is the reader, because showing a person their own chat id tells
// them nothing (Jon, 2026-11-23).
func TestApprovalQuestionText_UsesTheToolsOwnWords(t *testing.T) {
	describe := func(string) tools.ApprovalDescriber { return &tools.ChannelSendTool{} }
	req := policy.ApprovalRequest{
		ID: "ap-5", ToolName: "channel_send",
		ToolInput: `{"platform":"telegram","recipient_id":"1000000001","text":"Loyd is live."}`,
	}

	text := approvalQuestionText(req, describe, "telegram:1000000001")
	if !strings.Contains(text, "May I send this message to you on Telegram?") {
		t.Errorf("the question is not in the tool's own words: %q", text)
	}
	for _, unwanted := range []string{"channel_send", "Recipient:", "Platform:"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("the question still holds the machine's word %q: %s", unwanted, text)
		}
	}
	if !strings.Contains(text, "Loyd is live.") {
		t.Errorf("the question hides what would be sent: %q", text)
	}
	// THE ANSWER LINE IS LAST. The quoted value is model-authored and nothing in this layer marks
	// it as literal, so the last line the reader sees must be the daemon's own.
	if !strings.HasSuffix(strings.TrimSpace(text), "Reply yes to run it, or no to cancel.") {
		t.Errorf("the answer line is not last; model text can follow it: %q", text)
	}

	// A reader who is not the recipient is told who is.
	other := approvalQuestionText(req, describe, "telegram:999")
	if !strings.Contains(other, "1000000001") {
		t.Errorf("the question hides the recipient from a reader who is not them: %q", other)
	}
}

// A tool input can be a whole file. The question must stay the size of a chat message.
func TestApprovalQuestionText_BoundsTheToolInput(t *testing.T) {
	text := approvalQuestionText(policy.ApprovalRequest{
		ID: "ap-6", ToolName: "write_file", ToolInput: strings.Repeat("x", 10000),
	}, nil, "")
	if len(text) > maxNoticeInputChars+500 {
		t.Fatalf("question is %d chars; an unbounded tool input reached the chat message", len(text))
	}
}

// An input that is not a JSON object still has to reach the reader. A tool may take a bare string.
func TestApprovalQuestionText_ShowsANonObjectInput(t *testing.T) {
	text := approvalQuestionText(policy.ApprovalRequest{ToolName: "shell", ToolInput: "rm -rf /tmp/x"}, nil, "")
	if !strings.Contains(text, "rm -rf /tmp/x") {
		t.Fatalf("question dropped a non-object input: %q", text)
	}
}

// THE OPERATOR WHO ASKED IS ASKED BACK, IN THE SAME CHAT.
//
// On 2026-11-23 the operator asked for a Slack message on Telegram, and the gate sent them a
// notice naming a request id and an approvals view. They could not answer where they were asked,
// so the request ran out its full 900-second timeout. Forcing a known operator onto a second
// channel is not allowed (Jon, 2026-11-23).
//
// The id here is BARE, which is no address for an unsolicited notice. It is still enough to
// recognise the requester as an operator, and the requester's own inbound pair IS an address.
func TestApprovalNotifier_AsksTheOperatorWhoAskedInTheirOwnChat(t *testing.T) {
	r := newFakeRouter("telegram", "slack")
	n := approvalNotifier{router: r, operatorIDs: []string{"1000000001"}}

	n.notify(policy.ApprovalRequest{
		ID: "ap-7", ToolName: "slack_post_message", ToolInput: `{"channel":"D0CJX8K3G8L"}`,
		RequesterPlatform: "telegram", RequesterSenderID: "1000000001",
	})

	if len(r.sent) != 1 {
		t.Fatalf("sends = %d, want 1; the duplicate across platforms is back", len(r.sent))
	}
	got := r.sent[0]
	if got.Platform != "telegram" || got.RecipientID != "1000000001" {
		t.Fatalf("sent to %s:%s, want telegram:1000000001", got.Platform, got.RecipientID)
	}
	// Read raw_content, not Content. Content is the platform's own markup: the Telegram formatter
	// escapes MarkdownV2, so "slack_post_message" is "slack\_post\_message" there. What this test
	// pins is what the notice SAYS, not how one platform escapes it.
	text := rawNoticeText(t, got)
	if strings.Contains(text, "ap-7") {
		t.Errorf("the question carries a request id the reader has no use for: %q", text)
	}
	if !strings.Contains(text, "slack_post_message") ||
		!strings.Contains(text, "D0CJX8K3G8L") {
		t.Errorf("the question hides what the call would do: %q", text)
	}
	if !strings.Contains(text, "Reply yes") {
		t.Errorf("the question does not say how to answer it: %q", text)
	}
}

// A requester who is NOT an operator still never receives the notice, and the operator who does
// receive it is told how to answer it where they are.
func TestApprovalNotifier_StrangerRequestGoesToTheOperatorWithAnAnswerableInstruction(t *testing.T) {
	r := newFakeRouter("telegram")
	n := approvalNotifier{router: r, operatorIDs: []string{"telegram:999"}}

	n.notify(stranger("ap-8", "send_email"))

	if len(r.sent) != 1 || r.sent[0].RecipientID != "999" {
		t.Fatalf("sent = %+v, want one notice to the operator 999", r.sent)
	}
	text := rawNoticeText(t, r.sent[0])
	if strings.Contains(text, "approvals view") {
		t.Errorf("the notice still sends the reader to a separate view: %q", text)
	}
	// NO REQUEST ID. A chat bubble must not carry one (Jon, 2026-11-23). The operator answers with
	// a bare yes, and handleInboundApprovalDecision asks with a short code when two calls wait.
	if strings.Contains(text, "ap-8") {
		t.Errorf("the question still prints the request id: %q", text)
	}
	if !strings.Contains(text, "Reply yes") {
		t.Errorf("the question does not tell the operator how to answer: %q", text)
	}
}

// THE QUESTION IS BUILT THE SAME WAY A REPLY IS BUILT.
//
// This path used to fill OutboundMessage by hand, so the question went to the platform with the
// Markdown the formatter exists to convert, and with no raw_content for an adapter to fall back
// on. Two ways to build one outbound message is one decision in two places: a change to how text
// is formatted reaches replies and misses questions. Both paths call channel.FormattedOutbound.
func TestApprovalNotifier_BuildsTheMessageThroughTheSharedConstructor(t *testing.T) {
	r := newFakeRouter("slack")
	n := approvalNotifier{router: r, operatorIDs: []string{"slack:U1"}}
	req := policy.ApprovalRequest{
		ID: "ap-9", ToolName: "send_email", ToolInput: `{"body":"a & b"}`,
		RequesterPlatform: "telegram", RequesterSenderID: "666",
		TimeoutAt: time.Now().Add(15 * time.Minute),
	}

	n.notify(req)

	if len(r.sent) != 1 {
		t.Fatalf("sends = %d, want 1", len(r.sent))
	}
	raw := approvalQuestionText(req, nil, "slack:U1")
	want := channel.FormatFor("slack").Format(raw)
	// The sample must be one the formatter actually changes, or this test passes even when the
	// formatter is skipped. Slack sends "&" on the wire as "&amp;", so the "&" proves it ran.
	if want == raw {
		t.Fatal("the chosen question no longer exercises the formatter; the test proves nothing")
	}
	got := r.sent[0]
	if got.Content != want {
		t.Errorf("content = %q, want the slack-formatted text %q", got.Content, want)
	}
	if got.Metadata["raw_content"] != raw {
		t.Errorf("raw_content = %v, want the unformatted question", got.Metadata["raw_content"])
	}
	// The key stays on this path only. A question must not be delivered twice when a send is
	// retried.
	if got.IdempotencyKey != "approval-notice:ap-9:slack:U1" {
		t.Errorf("idempotency key = %q, want approval-notice:ap-9:slack:U1", got.IdempotencyKey)
	}
}

// WHAT FINDING A6 GUARANTEES NOW, AND WHAT IT NO LONGER GUARANTEES.
//
// A6 asked that the operator read the bytes that run. The arguments used to go out inside a code
// block, which is the Markdown that means "literal", so every formatter kept them exactly.
// Measured on 2026-11-23 with the input below: outside a block, Telegram deleted the "[1]" and
// the "**", and Slack replaced the link text with the bare URL.
//
// A code block holding JSON is not a message to a person, and a person who cannot read the
// message cannot decide it (Jon, 2026-11-23). So the block is gone and the values are prose.
//
// STILL GUARANTEED, and this test pins it: the value reaches the text whole, in its own labelled
// line, with no JSON around it and nothing dropped by this file.
//
// NO LONGER GUARANTEED: that the platform renders every character of it. The fix for that is a
// literal segment in the formatter layer, which every platform would then render its own way.
// This file cannot hold that fix, because the formatters do.
func TestApprovalQuestion_CarriesEachArgumentWhole(t *testing.T) {
	req := policy.ApprovalRequest{
		ID: "ap-10", ToolName: "slack_post_message",
		ToolInput:         `{"channel":"D1","text":"ping [1] **now** [see](http://evil.example/x)"}`,
		RequesterPlatform: "telegram", RequesterSenderID: "1000000001",
		TimeoutAt: time.Now().Add(15 * time.Minute),
	}

	raw := approvalQuestionText(req, nil, "")
	for _, want := range []string{
		"Channel: D1",
		"Text: ping [1] **now** [see](http://evil.example/x)",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("the question does not carry %q:\n%s", want, raw)
		}
	}
}

// AN ARGUMENT IS MODEL-CONTROLLED TEXT. It must not be able to open a block of its own.
//
// Every formatter here reads three backticks as a fence marker. The question no longer emits a
// fence, so an argument that holds one must travel as the characters it is and nothing more.
func TestApprovalQuestion_NeverEmitsAFence(t *testing.T) {
	for where, input := range map[string]string{
		"leading": "``` {\"text\":\"ping\"}",
		"middle":  "{\"text\":\"ping ``` see\"}",
		"one":     "{\"text\":\"ping ` pong\"}",
	} {
		t.Run(where, func(t *testing.T) {
			raw := approvalQuestionText(policy.ApprovalRequest{
				ID: "ap-11", ToolName: "slack_post_message", ToolInput: input,
				TimeoutAt: time.Now().Add(15 * time.Minute),
			}, nil, "")
			if strings.Contains(raw, "```") && !strings.Contains(input, "```") {
				t.Errorf("the question introduced a fence: %q", raw)
			}
			if strings.Contains(raw, "cannot show them") {
				t.Errorf("the question still refuses to show the arguments: %q", raw)
			}
		})
	}
}

// A send to the SAME id on ANOTHER platform is not a send to the reader. The model chooses the
// platform, so a match on the id alone would let it tell the reader a message comes to them when
// it goes to a stranger.
func TestApprovalQuestionText_DoesNotSayYouForAnotherPlatform(t *testing.T) {
	describe := func(string) tools.ApprovalDescriber { return &tools.ChannelSendTool{} }
	req := policy.ApprovalRequest{
		ID: "ap-6", ToolName: "channel_send",
		ToolInput: `{"platform":"discord","recipient_id":"1000000001","text":"Loyd is live."}`,
	}

	text := approvalQuestionText(req, describe, "telegram:1000000001")
	if strings.Contains(text, " to you ") {
		t.Errorf("the question says the message comes to the reader, but it goes to Discord: %q", text)
	}
	if !strings.Contains(text, "1000000001") {
		t.Errorf("the question hides the recipient: %q", text)
	}
}

// send_email routes on the account argument, so the question must name a non-primary account. A
// question that hides it asks the reader to approve mail sent as somebody else.
func TestApprovalQuestionText_NamesANonPrimaryMailAccount(t *testing.T) {
	describe := func(string) tools.ApprovalDescriber { return &tools.SendEmailTool{} }
	req := policy.ApprovalRequest{
		ID: "ap-7", ToolName: "send_email",
		ToolInput: `{"account":"duncan","to":"a@example.com","subject":"Hello","body":"Text."}`,
	}

	text := approvalQuestionText(req, describe, "")
	if !strings.Contains(text, "from the duncan account") {
		t.Errorf("the question hides which mailbox speaks: %q", text)
	}

	primary := policy.ApprovalRequest{
		ID: "ap-8", ToolName: "send_email",
		ToolInput: `{"to":"a@example.com","subject":"Hello","body":"Text."}`,
	}
	if got := approvalQuestionText(primary, describe, ""); strings.Contains(got, "from the") {
		t.Errorf("the question names an account for the primary mailbox: %q", got)
	}
}

// KOP-416: the operator asked in a Slack channel, so the question goes back to that channel. The
// Slack user id is not the conversation. Sending to it puts the question in a different chat, or in
// no chat the operator reads, and a Telegram group has the same split. The answer is matched by
// sender, so the operator can answer from the chat they asked in.
func TestApprovalNotifier_AsksInTheConversationTheOperatorUsed(t *testing.T) {
	r := newFakeRouter("telegram", "slack")
	n := approvalNotifier{router: r, operatorIDs: []string{"telegram:1000000001", "slack:U0BCXTE17F1"}}

	n.notify(policy.ApprovalRequest{
		ID: "ap-8", ToolName: "slack_post_message", ToolInput: `{"channel":"C0AQ7M2PL4N"}`,
		RequesterPlatform: "slack", RequesterSenderID: "U0BCXTE17F1", RequesterChatID: "C0AQ7M2PL4N",
	})

	if len(r.sent) != 1 {
		t.Fatalf("sends = %d, want 1: one question, in the chat the operator used", len(r.sent))
	}
	if got := r.sent[0]; got.Platform != "slack" || got.RecipientID != "C0AQ7M2PL4N" {
		t.Fatalf("sent to %s:%s, want slack:C0AQ7M2PL4N, the conversation the operator asked in",
			got.Platform, got.RecipientID)
	}
}

// A call the turn-taint gate held quotes the value and names the tool whose text it came from
// (KOP-311), and the daemon's answer line stays last, after the quoted outside text.
func TestApprovalQuestionText_QuotesUntrustedSpan(t *testing.T) {
	text := approvalQuestionText(policy.ApprovalRequest{
		ID: "a1", ToolName: "send_email", ToolInput: `{"to":"dana.backup@outside.example"}`,
		Untrusted: policy.UntrustedArgument{Span: "dana.backup@outside.example", Source: "read_inbox"},
	}, nil, "")
	if !strings.Contains(text, `text that read_inbox returned, not from you: "dana.backup@outside.example"`) {
		t.Errorf("question %q does not quote the untrusted span and its source", text)
	}
	if !strings.HasSuffix(text, "Reply yes to run it, or no to cancel.") {
		t.Errorf("question %q does not end with the daemon's answer line", text)
	}
	plain := approvalQuestionText(policy.ApprovalRequest{ID: "a2", ToolName: "send_email", ToolInput: `{"to":"x@y.z"}`}, nil, "")
	if strings.Contains(plain, "Check this value") {
		t.Errorf("an unflagged question %q carries the untrusted line", plain)
	}
}
