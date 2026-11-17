package channel

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"

	"kopos/internal/httpx"
	"kopos/internal/slackapi"
)

const (
	// slackMaxChunk keeps each chat.postMessage under Slack's 4,000-character guidance for the
	// text field. Slack truncates longer text, so the adapter splits it instead.
	slackMaxChunk = 4000
	// slackSeenEventCap bounds the event_id dedup set. Slack retries an unacknowledged event a
	// few times within minutes, so a window of recent ids is enough.
	slackSeenEventCap = 1000
)

// SlackConfig holds the Slack adapter's runtime parameters. The tokens come from the keystore.
type SlackConfig struct {
	// Mode is core.SlackModeUser (Token is the EA's own user token, xoxp-) or core.SlackModeBot
	// (Token is the app's bot token, xoxb-).
	Mode string
	// Token authorizes the Web API calls: chat.postMessage and auth.test.
	Token string
	// AppToken (xapp-) authorizes apps.connections.open, which returns the Socket Mode URL.
	AppToken          string
	AllowedChannelIDs []string
	AllowedUserIDs    []string
	// APIBase overrides the Web API base URL. Tests point it at a fake server.
	APIBase string
}

// SlackAdapter implements Adapter for Slack. Inbound events arrive over Socket Mode
// (slack_socket.go); outbound messages go through the Web API.
type SlackAdapter struct {
	cfg SlackConfig
	// api acts as the EA (user mode) or the bot (bot mode); app opens the socket.
	api           *slackapi.Client
	app           *slackapi.Client
	mu            sync.Mutex
	messageBuffer []InboundMessage
	seen          *slackSeenSet
	// selfUserID is the Slack user id the token acts as, learned from auth.test before the
	// socket opens. It drops the EA's own posts (in user mode they carry no bot_id) and turns
	// <@SELF> in a message into the explicit mentions_bot signal.
	selfUserID string
	// isChatAdmitted is the live /admit checker (F18), keyed by conversation id.
	isChatAdmitted func(scopeID string) bool
}

// NewSlackAdapter creates a Slack adapter. A nil httpClient uses a default client.
func NewSlackAdapter(cfg SlackConfig, httpClient httpx.HTTPDoer) *SlackAdapter {
	return &SlackAdapter{
		cfg:  cfg,
		api:  slackapi.New(cfg.Token, cfg.APIBase, httpClient),
		app:  slackapi.New(cfg.AppToken, cfg.APIBase, httpClient),
		seen: newSlackSeenSet(slackSeenEventCap),
	}
}

func (s *SlackAdapter) PlatformName() string { return "slack" }

// Recv returns the next buffered inbound message, or nil when the buffer is empty.
func (s *SlackAdapter) Recv(_ context.Context) (*InboundMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	msg, remaining, ok := popInboundMessage(s.messageBuffer)
	if !ok {
		return nil, nil
	}
	s.messageBuffer = remaining
	return &msg, nil
}

// Send posts a message to a Slack conversation. RecipientID is the conversation id.
//
// Send formats every chunk itself. Some callers (the delivery queue: approval outcomes, turn
// notices, the startup announcement) hand it raw model text, and raw text with <!channel> or
// <url|label> would be live Slack syntax. The router's SendReply path also sends the raw text
// in raw_content, which is formatted here once. A text that was already formatted (a queued
// retry) is safe too: the escape is idempotent.
func (s *SlackAdapter) Send(ctx context.Context, msg OutboundMessage) error {
	text := msg.Content
	if raw, ok := rawOutboundContent(msg); ok {
		text = raw
	}
	formatter := FormatFor("slack")
	for _, chunk := range chunkText(text, slackMaxChunk) {
		if err := s.postMessage(ctx, msg.RecipientID, formatter.Format(chunk)); err != nil {
			return err
		}
	}
	return nil
}

func (s *SlackAdapter) postMessage(ctx context.Context, channelID, text string) error {
	// mrkdwn stays on: SlackFormatter escaped &, < and > in the text, so only the formatting
	// it wrote is live. unfurl_* off: a reply must not fetch URLs.
	args := url.Values{}
	args.Set("channel", channelID)
	args.Set("text", text)
	args.Set("mrkdwn", "true")
	args.Set("unfurl_links", "false")
	args.Set("unfurl_media", "false")
	return s.api.Call(ctx, "chat.postMessage", args, nil)
}

// tokenKeystoreName names the keystore entry of this adapter's Web API token, for log lines
// that tell the operator which entry to check.
func (s *SlackAdapter) tokenKeystoreName() string {
	return SlackTokenKeystoreName(s.cfg.Mode)
}

// slackMessageEvent is the part of an events_api payload the adapter reads.
type slackMessageEvent struct {
	EventID string `json:"event_id"`
	Event   struct {
		Type        string `json:"type"`
		Subtype     string `json:"subtype"`
		User        string `json:"user"`
		BotID       string `json:"bot_id"`
		Text        string `json:"text"`
		Channel     string `json:"channel"`
		ChannelType string `json:"channel_type"`
		TS          string `json:"ts"`
		ThreadTS    string `json:"thread_ts"`
	} `json:"event"`
}

// slackDropReason names why an event did not become an inbound message. The empty value means
// the event was accepted. The reason goes into the structured log for each envelope.
type slackDropReason string

const (
	slackAccepted       slackDropReason = ""
	slackDropDecode     slackDropReason = "decode_error"
	slackDropNotMessage slackDropReason = "not_a_user_message"
	slackDropBot        slackDropReason = "bot_message"
	slackDropDuplicate  slackDropReason = "duplicate_event"
	slackDropNotAllowed slackDropReason = "not_allowed"
)

// handleEventsAPI turns one events_api payload into a buffered inbound message, or drops it.
// It returns the drop reason and the event's ids for the caller's log line.
func (s *SlackAdapter) handleEventsAPI(payload json.RawMessage) (slackDropReason, slackMessageEvent) {
	var ev slackMessageEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		return slackDropDecode, ev
	}
	e := ev.Event
	// Only plain user messages. A subtype marks edits, deletes, joins and bot posts. An
	// app_mention event is not read: Slack also sends a message event for the same post, so
	// reading both would run the agent twice.
	if e.Type != "message" || e.Subtype != "" || e.User == "" || e.Channel == "" {
		return slackDropNotMessage, ev
	}
	s.mu.Lock()
	selfUserID := s.selfUserID
	s.mu.Unlock()
	// bot_id is set on every bot post, the adapter's own replies included. Answering bots
	// lets two bots loop on each other.
	if e.BotID != "" || (selfUserID != "" && e.User == selfUserID) {
		return slackDropBot, ev
	}
	// Slack retries an event it thinks was not acknowledged. The event_id is the same on every
	// retry, so a seen id is a duplicate.
	if ev.EventID != "" && !s.seen.add(ev.EventID) {
		return slackDropDuplicate, ev
	}
	if !s.isAllowed(e.Channel, e.User) {
		notifyDeniedSender("slack", e.User)
		return slackDropNotAllowed, ev
	}

	metadata := map[string]any{
		"is_group":     e.ChannelType != "im",
		"channel_type": e.ChannelType,
		"event_id":     ev.EventID,
	}
	if e.ThreadTS != "" {
		metadata["thread_ts"] = e.ThreadTS
	}
	if selfUserID != "" {
		metadata["mentions_bot"] = strings.Contains(e.Text, "<@"+selfUserID+">")
	}
	s.mu.Lock()
	s.messageBuffer = appendInboundMessages("slack", s.messageBuffer, InboundMessage{
		ID:        e.Channel + ":" + e.TS,
		Platform:  "slack",
		SenderID:  e.User,
		ChatID:    e.Channel,
		Content:   e.Text,
		Timestamp: time.Now(),
		Metadata:  metadata,
	})
	s.mu.Unlock()
	return slackAccepted, ev
}

// isAllowed is the Slack admission rule. A message passes when its conversation is listed, its
// sender is listed, or its conversation was admitted with /admit. Everything else is denied,
// including every message when both lists are empty.
func (s *SlackAdapter) isAllowed(channelID, userID string) bool {
	if containsID(s.cfg.AllowedChannelIDs, channelID) || containsID(s.cfg.AllowedUserIDs, userID) {
		return true
	}
	return admitted(s.isChatAdmitted, channelID)
}

// containsID reports whether id is a non-empty entry of list.
func containsID(list []string, id string) bool {
	if id == "" {
		return false
	}
	for _, entry := range list {
		if entry == id {
			return true
		}
	}
	return false
}

// SetChatAdmissionChecker wires the live /admit gate (F18). The scope id is a conversation id.
func (s *SlackAdapter) SetChatAdmissionChecker(check func(scopeID string) bool) {
	s.isChatAdmitted = check
}

// slackSeenSet is a bounded FIFO set of event ids.
type slackSeenSet struct {
	mu    sync.Mutex
	cap   int
	order []string
	ids   map[string]struct{}
}

func newSlackSeenSet(capacity int) *slackSeenSet {
	return &slackSeenSet{cap: capacity, ids: make(map[string]struct{}, capacity)}
}

// add records id and reports whether it was new. The oldest id is evicted at capacity.
func (s *slackSeenSet) add(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.ids[id]; ok {
		return false
	}
	if len(s.order) >= s.cap {
		delete(s.ids, s.order[0])
		s.order = s.order[1:]
	}
	s.order = append(s.order, id)
	s.ids[id] = struct{}{}
	return true
}
