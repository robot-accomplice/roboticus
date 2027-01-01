// Code organization: part of package daemon, split by responsibility (~500-line cap).
//
// THE APPROVAL NOTICE. It tells the operator that a gated tool call waits for a decision.
//
// WHY THIS IS NOT TELEGRAM-SPECIFIC ANY MORE (KOP-416). It used to hold one Telegram sender and a
// hardcoded platform constant, so the notice for a turn that arrived on any other channel was
// addressed to Telegram and the operator never saw it. The request then ran out its
// approvals.timeout_seconds in silence. Measured on loyd 2026-11-20: two gated calls stalled for
// 15 and 30 minutes. The delivery mechanism was already channel-agnostic -- channel.Router.SendTo
// routes by platform and every adapter implements Send -- so the fix is to use it.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/tools"
	"roboticus/internal/channel"
	"roboticus/internal/core"
)

// approvalNoticeTimeout bounds one send. The notice is best-effort, so a slow channel must not
// hold a goroutine open for long.
const approvalNoticeTimeout = 15 * time.Second

// noticeRouter is the slice of channel.Router the notifier needs, so a test can use a fake.
type noticeRouter interface {
	SendTo(ctx context.Context, platform string, msg channel.OutboundMessage) error
	Adapters() map[string]channel.Adapter
}

// operatorRoute is one address a notice can be delivered to.
type operatorRoute struct {
	platform string
	id       string
}

// approvalNotifier tells the configured operator that a gated tool call waits for a decision.
//
// It notifies the OPERATOR, never the requester. The requester may be any external sender, and
// the notice names the tool and the request id that decides it: sending it back to the requester
// would hand an untrusted sender the means to see, and act on, a pending privileged call.
type approvalNotifier struct {
	router      noticeRouter
	operatorIDs []string // security.operator_sender_ids
	// describe finds the tool named in a request, so the question can use the tool's OWN words
	// for its own call. It returns nil when no tool is found, and the generic render is used.
	// The daemon supplies it over the tool registry: this is the only place that knows both.
	describe func(toolName string) tools.ApprovalDescriber
}

// isOperator reports whether (platform, id) names a configured operator.
//
// A BARE entry ("12345") matches ANY platform. That is exactly what grants operator AUTHORITY
// everywhere else in the config, and this asks the same question, so the two answers cannot
// disagree. A QUALIFIED entry ("slack:U0B") matches only its own platform.
func (n approvalNotifier) isOperator(platform, id string) bool {
	platform = strings.TrimSpace(strings.ToLower(platform))
	id = strings.TrimSpace(id)
	if platform == "" || id == "" {
		return false
	}
	for _, entry := range n.operatorIDs {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if p, want, ok := strings.Cut(entry, core.AddressPlatformSep); ok {
			if strings.TrimSpace(strings.ToLower(p)) == platform && strings.TrimSpace(want) == id {
				return true
			}
			continue
		}
		if entry == id {
			return true
		}
	}
	return false
}

// operatorRoutes resolves security.operator_sender_ids to ADDRESSES for an unsolicited notice.
//
// ONLY A QUALIFIED ENTRY IS AN ADDRESS. A bare id names no platform, and nothing can work out
// which platform owns it: channel.Adapter has PlatformName, Recv and Send, and no membership
// test, so the only way to ask is to send and read the bounce.
//
// This file used to guess, by expanding a bare entry to one route per registered adapter.
// Measured on loyd 2026-11-23: one approval produced EIGHT notices for two operator ids. Two
// arrived. Two bounced from Gmail with 553 "the recipient address <1000000001> is not a valid
// RFC 5321 address". One bounced from Telegram with 400 "chat not found". Three more logged
// "approval notice sent" for ids that cannot have matched anything (Jon, 2026-11-23).
//
// A bare entry still grants operator AUTHORITY (see isOperator). It just cannot be written to.
// The warning names the qualified form, because the operator cannot see this defect any other
// way: the fan-out logged success.
func (n approvalNotifier) operatorRoutes() []operatorRoute {
	adapters := n.router.Adapters()
	var routes []operatorRoute
	for _, entry := range n.operatorIDs {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		platform, id, qualified := strings.Cut(entry, core.AddressPlatformSep)
		platform = strings.TrimSpace(strings.ToLower(platform))
		id = strings.TrimSpace(id)
		if !qualified {
			log.Warn().Str("operator_id", entry).Str("registered_platforms", n.registeredPlatforms()).
				Msg("security.operator_sender_ids holds an id with no channel, so no notice can be " +
					"addressed to it. Write it as <platform>:<id>, for example telegram:12345.")
			continue
		}
		if id == "" {
			log.Warn().Str("operator_id", entry).Msg("security.operator_sender_ids holds a channel with no id")
			continue
		}
		if _, registered := adapters[platform]; !registered {
			log.Warn().Str("operator_id", entry).Str("registered_platforms", n.registeredPlatforms()).
				Msg("security.operator_sender_ids names a channel that is not registered")
			continue
		}
		routes = append(routes, operatorRoute{platform: platform, id: id})
	}
	sort.Slice(routes, func(i, j int) bool { // stable order, so a log or a test reads the same every run
		if routes[i].platform != routes[j].platform {
			return routes[i].platform < routes[j].platform
		}
		return routes[i].id < routes[j].id
	})
	return routes
}

// noticeRoutes is the ONE place that answers who must be told about this request.
//
// It has four cases, in order.
//
//  1. No operator identity is configured. Nobody can decide, so the gate must refuse.
//
//  2. THE REQUESTER IS AN OPERATOR, IN A CHAT. The person who must decide is the person already
//     in the conversation, so the question goes back to that one chat and nowhere else. Pointing
//     them at another surface would force a known operator to open a second channel to answer a
//     question they were just asked, which is not allowed (Jon, 2026-11-23).
//
//  3. THE REQUEST CAME FROM A TRANSPORT WITH NO PERSON IN IT: the HTTP API, a cron tick, the
//     control surface. There is nobody in that conversation to ask, and pushing the question at
//     an operator who made no call is the 2026-11-23 defect itself. So no route, and an error,
//     which makes the gate refuse the call at once with a named reason instead of parking it for
//     approvals.timeout_seconds. Every notice Jonathan received that day came from such a
//     session, and the one he quoted ran the full 900 seconds before it timed out.
//
//  4. A REAL PERSON ON A CHAT CHANNEL WHO IS NOT AN OPERATOR. The requester may be any external
//     sender, so handing them a pending privileged call is the harm the fan-out guarded against.
//     The notice goes to the configured operators instead.
func (n approvalNotifier) noticeRoutes(r policy.Requester) ([]operatorRoute, error) {
	if len(n.operatorIDs) == 0 {
		return nil, fmt.Errorf("security.operator_sender_ids is empty, so no operator identity is configured")
	}
	platform := strings.TrimSpace(strings.ToLower(r.Platform))
	id := strings.TrimSpace(r.SenderID)
	// The question goes back to the operator's own chat only where that chat can decide (KOP-310).
	// An operator who asked by email is asked on the channels that can decide, below.
	if core.ChannelCanDecideApproval(platform) && id != "" && n.isOperator(platform, id) {
		// Address the conversation, not the person: a Slack channel or a Telegram group has its
		// own id (KOP-416). With no conversation id, the sender id is the direct chat.
		chat := strings.TrimSpace(r.ChatID)
		if chat == "" {
			chat = id
		}
		return []operatorRoute{{platform: platform, id: chat}}, nil
	}
	if !core.ChannelIsConnector(platform) {
		return nil, fmt.Errorf("the call came from %q, which is not a chat channel, so there is no "+
			"person in this conversation to ask", r.Platform)
	}
	routes := n.operatorRoutes()
	if len(routes) == 0 {
		return nil, fmt.Errorf("no configured operator id names a registered channel "+
			"(registered platforms: %s). Write each id in security.operator_sender_ids as "+
			"<platform>:<id>", n.registeredPlatforms())
	}
	// A notice that no route can answer would let the request run out its timeout in silence,
	// which is the 2026-11-23 defect. An email notice alone answers nothing (KOP-310).
	if !anyRouteCanDecide(routes) {
		return nil, errors.New("no configured operator id names a channel that can decide an approval " +
			"(email cannot). Add a Slack or Telegram id to security.operator_sender_ids")
	}
	return routes, nil
}

// CanReachOperator answers from configuration only, on the gate's own path. See the interface.
func (n approvalNotifier) CanReachOperator(requester policy.Requester) error {
	_, err := n.noticeRoutes(requester)
	return err
}

func (n approvalNotifier) registeredPlatforms() string {
	adapters := n.router.Adapters()
	if len(adapters) == 0 {
		return "none"
	}
	names := make([]string, 0, len(adapters))
	for name := range adapters {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// NotifyPending sends the notices in the background. RequestApproval calls it on the turn's path,
// and a channel round trip must not delay the gate.
func (n approvalNotifier) NotifyPending(req policy.ApprovalRequest) {
	go n.notify(req)
}

func (n approvalNotifier) notify(req policy.ApprovalRequest) {
	routes, err := n.noticeRoutes(policy.Requester{
		SenderID: req.RequesterSenderID, Platform: req.RequesterPlatform, ChatID: req.RequesterChatID,
	})
	if err != nil {
		// The manager asked the same question before it parked the request, so it has already
		// refused this call. Reaching here means the configuration changed in between.
		log.Warn().Err(err).Str("approval_id", req.ID).
			Msg("no one can be told about this approval, so no notice was sent")
		return
	}
	deciders := decidingPlatforms(routes)
	for _, route := range routes {
		reader := core.QualifiedAddress(route.platform, route.id)
		if !core.ChannelCanDecideApproval(route.platform) {
			n.send(route, approvalNoticeOnlyText(req, n.describe, reader, deciders), req, false, "approval notice sent (this channel cannot decide)")
			continue
		}
		n.send(route, approvalQuestionText(req, n.describe, reader), req, true, "approval question sent")
	}
}

// buttons asks the connector to add Approve and Reject, on a channel that can decide.
func (n approvalNotifier) send(route operatorRoute, content string, req policy.ApprovalRequest, buttons bool, sentMsg string) {
	ctx, cancel := context.WithTimeout(context.Background(), approvalNoticeTimeout)
	// Build the message the same way a reply is built. This path used to fill OutboundMessage by
	// hand, so the notice skipped the platform formatter every other outbound message goes through.
	// The idempotency key is set after, because only this path needs one: a notice must not be
	// delivered twice when a send is retried.
	msg := channel.FormattedOutbound(route.platform, route.id, content)
	msg.IdempotencyKey = fmt.Sprintf("approval-notice:%s:%s:%s", req.ID, route.platform, route.id)
	if buttons {
		msg.ApprovalButtonsFor = req.ID
	}
	err := n.router.SendTo(ctx, route.platform, msg)
	cancel()
	if err != nil {
		log.Warn().Err(err).Str("approval_id", req.ID).
			Str("platform", route.platform).Str("recipient", route.id).
			Msg("failed to send the approval notice (the request still waits)")
		return
	}
	log.Info().Str("approval_id", req.ID).
		Str("platform", route.platform).Str("recipient", route.id).
		Msg(sentMsg)
}

// maxNoticeInputChars bounds the tool input quoted in the notice. A notice is read on a phone, and
// a tool input can be a whole file. The operator needs enough to recognise the call, not all of it.
const maxNoticeInputChars = 200

// approvalQuestionText is the ONE text a person reads when a gated call waits for them.
//
// THERE IS NO SECOND SHAPE. There used to be two: a "question" for the operator who asked, and a
// "notice" for an operator who did not. Both asked the same person the same yes-or-no question
// about the same call, so the second shape was only a second place to keep the wording right. The
// notice is the shape that drifted (Jon, 2026-11-23).
//
// approvalCallText describes the call itself. A gated tool that implements ApprovalDescriber
// writes its own sentence, because only the tool knows what its arguments MEAN. Everything else
// falls back to the generic labelled render, which can only print the schema's argument names.
//
// The fixed answer line always follows this text, never precedes it. A described value is
// model-authored and nothing here marks it as literal, so the last line a reader sees is always
// the daemon's own.
func approvalCallText(req policy.ApprovalRequest, describe func(string) tools.ApprovalDescriber, reader string) string {
	if describe != nil {
		if d := describe(req.ToolName); d != nil {
			if text := strings.TrimSpace(d.ApprovalQuestion(req.ToolInput, reader)); text != "" {
				return text
			}
		}
	}
	return strings.TrimRight(fmt.Sprintf("Before I run %s:\n%s", req.ToolName, noticeInputBlock(req.ToolInput)), "\n")
}

// WHAT IT LEAVES OUT, and why. Nothing a person cannot act on goes in a chat bubble.
//   - No request id. The reader answers in their own chat and the daemon finds the row from their
//     identity. The id is 65 characters of hex that no person types.
//   - No raw arguments. The call is described as labelled lines, not as the JSON the model sent.
//   - No requester. "api:api" names a transport, not a person, and the reader decides on what the
//     call DOES, not on where it came from.
//   - No rule name. "mutates_authority_layer" is the gate's vocabulary for why it held the call.
//     The reader decides on what the call does, not on which rule caught it.
//   - No "approvals view" line. That line is the second channel this work removes.
//
// WHAT IT KEEPS. What the call does, in the tool's own words where the tool has them, and the time
// the answer must arrive. The 2026-11-23 case shows why the arguments matter: the model looked up a
// Slack user and built a DM channel id the operator never typed.
func approvalQuestionText(req policy.ApprovalRequest, describe func(string) tools.ApprovalDescriber, reader string) string {
	var b strings.Builder
	b.WriteString(approvalCallText(req, describe, reader))
	b.WriteString("\n\n")
	// A call the turn-taint gate held names where its value came from (KOP-311). The operator
	// did not ask for the value. An outside author wrote it, and the model copied it.
	if req.Untrusted.Span != "" {
		fmt.Fprintf(&b, "Check this value first. It comes from text that %s returned, not from you: %q\n\n",
			req.Untrusted.Source, req.Untrusted.Span)
	}
	if !req.TimeoutAt.IsZero() {
		fmt.Fprintf(&b, "I wait for your answer until %s.\n", req.TimeoutAt.Format("15:04"))
	}
	b.WriteString("Reply yes to run it, or no to cancel.")
	return b.String()
}

// noticeInputBlock renders the tool arguments as one "Label: value" line each.
//
// ONE RENDERER FOR EVERY TOOL. It reads the argument names the tool itself declared, so a new tool
// needs no code here. A per-tool sentence would be a table to keep in step with every schema.
//
// WHAT IT GAVE UP, and the evidence against it. The arguments used to go out inside a code block,
// because a code block is the Markdown that says "this is literal" and every formatter keeps it
// verbatim. Measured on 2026-11-23 with {"text":"ping [1] **now** [see](http://evil.example/x)"}:
// in prose, Telegram dropped the "[1]" and the "**", and Slack replaced the link text with the
// bare URL. That evidence still stands, and these lines are prose, so a value that holds Markdown
// renders without those characters.
//
// It is still the right trade here. A code block holding JSON is not a message to a person, and a
// person who cannot read the message cannot decide it. The systemic fix is a literal segment in
// the formatter layer, which every platform would then render its own way; this file cannot hold
// that fix, because the formatters do.
func noticeInputBlock(toolInput string) string {
	input := strings.TrimSpace(toolInput)
	if input == "" {
		return ""
	}
	lines, ok := noticeArgumentLines(input)
	if !ok {
		// Not a JSON object: show the text as it is, on one line. A tool may take a bare string.
		return truncateNoticeInput(input) + "\n"
	}
	return strings.Join(lines, "\n") + "\n"
}

// noticeArgumentLines renders a JSON object of arguments IN SOURCE ORDER. A map would lose that
// order and reorder the lines between notices for the same tool, so it reads the tokens.
//
// It reports false for anything that is not a JSON object with at least one member, and the caller
// falls back to the raw text. It never reports a partial list: an input it cannot read completely
// is an input it must not summarize.
func noticeArgumentLines(input string) ([]string, bool) {
	dec := json.NewDecoder(strings.NewReader(input))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, false
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, false
	}
	var lines []string
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, false
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, false
		}
		lines = append(lines, noticeArgumentLabel(key)+": "+noticeArgumentValue(raw))
	}
	if len(lines) == 0 {
		return nil, false
	}
	return lines, true
}

// noticeArgumentLabel turns an argument name into a label a person reads. "recipient_id" becomes
// "Recipient". The id suffix is how a schema says "this field is an identifier", which the value
// already shows.
func noticeArgumentLabel(key string) string {
	label := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(key)), "_id")
	label = strings.ReplaceAll(label, "_", " ")
	if label == "" {
		return key
	}
	runes := []rune(label)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

// noticeArgumentValue renders one argument value. A JSON string loses its quotes and escapes; any
// other value is shown as it was written.
func noticeArgumentValue(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return truncateNoticeInput(s)
	}
	return truncateNoticeInput(string(raw))
}

func truncateNoticeInput(input string) string {
	input = strings.Join(strings.Fields(input), " ") // one line: a notice is read in a chat bubble
	if len([]rune(input)) <= maxNoticeInputChars {
		return input
	}
	return string([]rune(input)[:maxNoticeInputChars]) + "..."
}

// wireApprovalNotices installs the notifier.
//
// It installs one whenever a router exists, even with no operator configured, so that
// CanReachOperator can NAME the reason nobody can be told. Leaving the notifier nil would restore
// the silent stall this file exists to remove.
func (b *daemonBuilder) wireApprovalNotices() {
	if b.approvalMgr == nil || b.router == nil {
		return
	}
	b.approvalMgr.SetNotifier(approvalNotifier{
		router:      b.router,
		operatorIDs: b.cfg.Security.OperatorSenderIDs,
		describe:    b.approvalDescriber(),
	})
}

// noticeArgumentSummary renders the arguments on ONE line, for a list where each waiting call gets
// a line of its own. It is the same renderer as the notice, joined differently.
func noticeArgumentSummary(toolInput string) string {
	lines, ok := noticeArgumentLines(strings.TrimSpace(toolInput))
	if !ok {
		return truncateNoticeInput(toolInput)
	}
	return strings.Join(lines, "; ")
}

// approvalDescriber looks a gated tool up in the registry and reports whether it can describe its
// own calls. The daemon is the only layer that holds both the registry and the notifier, so the
// lookup lives here rather than in either of them.
func (b *daemonBuilder) approvalDescriber() func(string) tools.ApprovalDescriber {
	if b.tools == nil {
		return nil
	}
	registry := b.tools
	return func(name string) tools.ApprovalDescriber {
		d, _ := registry.Get(name).(tools.ApprovalDescriber)
		return d
	}
}
