package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"kopos/internal/httpx"
)

const (
	slackAPIBase = "https://slack.com/api"
	// slackMaxChunk keeps each chat.postMessage under Slack's 4,000-character guidance for the
	// text field. Slack truncates longer text, so the adapter splits it instead.
	slackMaxChunk = 4000
	// slackSeenEventCap bounds the event_id dedup set. Slack retries an unacknowledged event a
	// few times within minutes, so a window of recent ids is enough.
	slackSeenEventCap = 1000
)

// SlackConfig holds the Slack adapter's runtime parameters. The tokens come from the keystore.
type SlackConfig struct {
	// BotToken (xoxb-) authorizes chat.postMessage and auth.test.
	BotToken string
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
	cfg           SlackConfig
	client        httpx.HTTPDoer
	mu            sync.Mutex
	messageBuffer []InboundMessage
	seen          *slackSeenSet
	// botUserID is the bot's own Slack user id, learned from auth.test when a socket session
	// starts. It turns <@BOTID> in a message into the explicit mentions_bot signal.
	botUserID string
	// isChatAdmitted is the live /admit checker (F18), keyed by conversation id.
	isChatAdmitted func(scopeID string) bool
}

// NewSlackAdapter creates a Slack adapter. A nil httpClient uses a default client.
func NewSlackAdapter(cfg SlackConfig, httpClient httpx.HTTPDoer) *SlackAdapter {
	if cfg.APIBase == "" {
		cfg.APIBase = slackAPIBase
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &SlackAdapter{cfg: cfg, client: httpClient, seen: newSlackSeenSet(slackSeenEventCap)}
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
func (s *SlackAdapter) Send(ctx context.Context, msg OutboundMessage) error {
	for _, chunk := range chunkText(msg.Content, slackMaxChunk) {
		if err := s.postMessage(ctx, msg.RecipientID, chunk); err != nil {
			return err
		}
	}
	return nil
}

func (s *SlackAdapter) postMessage(ctx context.Context, channelID, text string) error {
	// mrkdwn stays on: SlackFormatter already escaped &, < and > in the model's text, so only
	// the formatting the formatter wrote is live. unfurl_* off: a reply must not fetch URLs.
	payload := map[string]any{
		"channel":      channelID,
		"text":         text,
		"mrkdwn":       true,
		"unfurl_links": false,
		"unfurl_media": false,
	}
	var out struct{}
	return s.callAPI(ctx, "chat.postMessage", s.cfg.BotToken, payload, &out)
}

// slackAPIError is the error for an HTTP failure or an ok:false body from the Web API.
type slackAPIError struct {
	Method string
	Status int
	Code   string
}

func (e *slackAPIError) Error() string {
	return fmt.Sprintf("slack %s: status %d, error %q", e.Method, e.Status, e.Code)
}

// callAPI POSTs a JSON body to a Web API method and decodes the reply into out. Slack reports
// most failures as HTTP 200 with ok:false, so both the status and the ok field are checked.
func (s *SlackAdapter) callAPI(ctx context.Context, method, token string, payload, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.APIBase+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("slack %s: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("slack %s: read body: %w", method, err)
	}
	var envelope struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &envelope)
	if resp.StatusCode != http.StatusOK || !envelope.OK {
		return &slackAPIError{Method: method, Status: resp.StatusCode, Code: envelope.Error}
	}
	return json.Unmarshal(raw, out)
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
	botUserID := s.botUserID
	s.mu.Unlock()
	// bot_id is set on every bot post, the adapter's own replies included. Answering bots
	// lets two bots loop on each other.
	if e.BotID != "" || (botUserID != "" && e.User == botUserID) {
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
	if botUserID != "" {
		metadata["mentions_bot"] = strings.Contains(e.Text, "<@"+botUserID+">")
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
