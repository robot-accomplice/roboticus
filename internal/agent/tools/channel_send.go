package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"roboticus/internal/core"
)

// ToolChannelSend starts a message on a chat channel the daemon has registered.
const ToolChannelSend = toolNameChannelSend

// ChannelSendTools are the outbound chat tools a person must approve. The daemon puts them on
// the approval gate (appendChannelSendGatedTools) and they refuse without a confirmed approval.
var ChannelSendTools = []string{ToolChannelSend}

// ChannelSender is the outbound surface channel_send uses. The daemon implements it over
// *channel.Router, which formats the text for the platform, stamps the idempotency key and
// queues a transient failure for retry.
//
// The types are primitives on purpose. internal/agent/tools imports no channel package today,
// and an adapter in the daemon keeps it that way (the pattern internal/db/approvals_creator.go
// already follows).
type ChannelSender interface {
	// SendOnChannel sends content to recipientID on platform. The key identifies the LOGICAL
	// message so an adapter can refuse to send the same one twice.
	SendOnChannel(ctx context.Context, platform, recipientID, content, key string) error
	// RegisteredChannels names every channel adapter the daemon has registered.
	RegisteredChannels() []string
}

// channelSendExcluded are registered channels channel_send refuses, and why. Every one has its
// own tool or is not a chat message at all, so sending here would be a second path to the same
// decision.
//
// This is the ONE place that answers "may channel_send use this channel". The daemon hands over
// the whole registered set and this map decides, so a new adapter is sendable the day it lands
// unless it is named here.
var channelSendExcluded = map[string]string{
	"slack":    "slack_post_message posts in Slack. It replies in a thread and returns the message ts, which this tool cannot.",
	"email":    "send_email and draft_email write mail. Mail needs a subject and a From identity, which a chat message has not.",
	"calendar": "the calendar_* tools read and write the diary. A calendar is not a chat.",
	"voice":    "voice is a call, not a message.",
	"a2a":      "a2a carries agent-to-agent protocol traffic, not a message to a person.",
}

// ChannelSendExcludes reports whether channel_send refuses this channel. The daemon asks so
// it can decide whether any sendable channel is enabled, without a second copy of the list.
func ChannelSendExcludes(platform string) bool {
	_, excluded := channelSendExcluded[strings.ToLower(strings.TrimSpace(platform))]
	return excluded
}

const channelSendNotApproved = "This message was not approved by a person, so nothing was sent. A message the agent starts on a chat channel runs only through the approval gate."

// NewChannelSendTools returns the outbound chat tools.
func NewChannelSendTools(sender ChannelSender) []Tool {
	return []Tool{&ChannelSendTool{sender}}
}

// channelSendRecord is the tool_calls-ledger record of one send (Rule 13). The RCA needs the
// platform, the recipient and the idempotency key to find the message on the platform and in the
// delivery queue, and to tie both to this call. The text itself is NOT recorded here: it is
// already in the approval request the operator read.
type channelSendRecord struct {
	Action         string `json:"action"`
	Platform       string `json:"platform"`
	RecipientID    string `json:"recipient_id"`
	Chars          int    `json:"chars"`
	IdempotencyKey string `json:"idempotency_key"`
}

// ChannelSendTool starts a message as the EA on one registered chat channel.
//
// It STARTS a message. A reply to an inbound message goes out on the channel reply path and
// needs no tool.
type ChannelSendTool struct{ s ChannelSender }

func (t *ChannelSendTool) Name() string    { return ToolChannelSend }
func (t *ChannelSendTool) Risk() RiskLevel { return RiskDangerous }

func (t *ChannelSendTool) Description() string {
	return "Start a proactive message as the EA on another chat channel, for example Telegram, WhatsApp, Discord, Signal or Matrix. Do not call channel_send to reply to the current conversation; your normal text response is delivered automatically. Set platform to the channel name and recipient_id to the chat or user id on that platform. A person must approve each message. Use slack_post_message for Slack and send_email for mail."
}

func (t *ChannelSendTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"platform":{"type":"string","description":"Channel name, for example telegram, whatsapp, discord, signal or matrix"},"recipient_id":{"type":"string","description":"Chat or user id on that platform, for example a Telegram chat id"},"text":{"type":"string","description":"Message text"}},"required":["platform","recipient_id","text"]}`)
}

func decodeChannelSendArgs(params string) (platform, recipient, text string, err error) {
	var args struct {
		Platform    string `json:"platform"`
		Channel     string `json:"channel"`
		RecipientID string `json:"recipient_id"`
		Recipient   string `json:"recipient"`
		Text        string `json:"text"`
		Message     string `json:"message"`
		Content     string `json:"content"`
	}
	if err = json.Unmarshal([]byte(strings.TrimSpace(params)), &args); err != nil {
		return "", "", "", err
	}
	platform = strings.ToLower(strings.TrimSpace(args.Platform))
	if platform == "" {
		platform = strings.ToLower(strings.TrimSpace(args.Channel))
	}
	recipient = strings.TrimSpace(args.RecipientID)
	if recipient == "" {
		recipient = strings.TrimSpace(args.Recipient)
	}
	text = strings.TrimSpace(args.Text)
	if text == "" {
		text = strings.TrimSpace(args.Message)
	}
	if text == "" {
		text = strings.TrimSpace(args.Content)
	}
	return platform, recipient, text, nil
}

func (t *ChannelSendTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	platform, recipient, text, err := decodeChannelSendArgs(params)
	if err != nil {
		return nil, fmt.Errorf("decode %s params: %w", ToolChannelSend, err)
	}
	if platform == "" || recipient == "" || text == "" {
		return channelSendFailed("platform, recipient_id and text are required")
	}
	// The approval gate, and the same fail-closed rule slackWriteApproved documents: the loop
	// sets ConsentConfirmed only when approvals are enabled and a person cleared THIS call. With
	// approvals disabled the loop warns and proceeds, so a send on that path would speak for the
	// EA with no human decision. Refuse instead.
	if tctx == nil || !tctx.ConsentConfirmed {
		return channelSendFailed(channelSendNotApproved)
	}
	if msg, ok := t.refuseChannel(platform); !ok {
		return channelSendFailed(msg)
	}
	key := channelSendKey(platform, recipient, text)
	if err := t.s.SendOnChannel(ctx, platform, recipient, text, key); err != nil {
		// The error text does NOT reach the model. It carries the platform API's HTTP response
		// body verbatim (internal/channel/telegram_send.go embeds it), which is remote content
		// this tool does not mark as third-party text. slackCallFailed takes the same position:
		// it maps a TYPED error against a fixed list of codes and lets anything else fail as a Go
		// error, so no unmapped remote string is ever rendered to the model.
		//
		// There is no typed error across the router's platforms to map, so the refusal is one
		// fixed category. The sender logs the raw error against this idempotency key, so the
		// operator reads the real cause in the log and can tie it to this call.
		return channelSendFailed(fmt.Sprintf("The %s channel did not accept the message, so nothing was sent. The reason is in the daemon log against idempotency key %s.", platform, key))
	}
	meta, err := json.Marshal(channelSendRecord{
		Action: toolNameChannelSend, Platform: platform, RecipientID: recipient,
		Chars: len([]rune(text)), IdempotencyKey: key,
	})
	if err != nil {
		return nil, fmt.Errorf("encode channel send record: %w", err)
	}
	return &Result{
		Output:   fmt.Sprintf("Sent the message on %s to %s.", platform, recipient),
		Metadata: meta, Source: "builtin", Outcome: OutcomeSuccess,
	}, nil
}

// refuseChannel reports whether channel_send may use this platform, and the refusal to show the
// model when it may not. An unregistered name and an excluded name are different mistakes, so
// they read differently: one names the channels that exist, the other names the right tool.
func (t *ChannelSendTool) refuseChannel(platform string) (string, bool) {
	if why, excluded := channelSendExcluded[platform]; excluded {
		return fmt.Sprintf("%s does not send on %s: %s", ToolChannelSend, platform, why), false
	}
	var sendable []string
	for _, name := range t.s.RegisteredChannels() {
		name = strings.ToLower(strings.TrimSpace(name))
		if _, excluded := channelSendExcluded[name]; !excluded {
			sendable = append(sendable, name)
		}
	}
	for _, name := range sendable {
		if name == platform {
			return "", true
		}
	}
	sort.Strings(sendable)
	if len(sendable) == 0 {
		return fmt.Sprintf("No chat channel is registered, so %s cannot send anything.", ToolChannelSend), false
	}
	return fmt.Sprintf("No channel called %q is registered. These are: %s.", platform, strings.Join(sendable, ", ")), false
}

// channelSendKey identifies the LOGICAL message. Recovery can re-queue a row after a send that
// already reached the platform, and only the adapter can notice; the key is what it compares. It
// covers the content as well as the destination, so two different messages to one recipient in
// one turn are two messages.
func channelSendKey(platform, recipient, text string) string {
	sum := sha256.Sum256([]byte(platform + "\x00" + recipient + "\x00" + text))
	return "channel-send:" + platform + ":" + hex.EncodeToString(sum[:8])
}

func channelSendFailed(msg string) (*Result, error) {
	return &Result{Output: msg, Source: "builtin", Outcome: OutcomeFailed}, nil
}

// ApprovalQuestion describes one send to the person who must approve it (ApprovalDescriber).
//
// It names the channel and the recipient, then quotes the message. It says "you" when the
// recipient is the reader, because showing a person their own chat id tells them nothing and the
// 2026-11-23 notice did exactly that.
//
// THE MATCH IS ON THE WHOLE ADDRESS, platform and id. The model chooses both. Matching the id
// alone would say "you" for a send to the same number on a DIFFERENT platform, so the question
// would tell a person a message comes to them when it goes to a stranger.
func (t *ChannelSendTool) ApprovalQuestion(args, reader string) string {
	platformRaw, recipient, text, err := decodeChannelSendArgs(args)
	if err != nil {
		return ""
	}
	if text == "" || recipient == "" {
		return ""
	}
	who := recipient
	// The reader is split rather than lower-cased whole: a platform name is case-insensitive, a
	// chat id is not.
	if rp, rid, ok := core.SplitQualifiedAddress(reader); ok && core.QualifiedAddress(platformRaw, recipient) == core.QualifiedAddress(rp, rid) {
		who = "you"
	}
	platform := platformLabel(platformRaw)
	if platform == "" {
		return fmt.Sprintf("May I send this message to %s?\n\n%s", who, quoteForApproval(text))
	}
	return fmt.Sprintf("May I send this message to %s on %s?\n\n%s", who, platform, quoteForApproval(text))
}
