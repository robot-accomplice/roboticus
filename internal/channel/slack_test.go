package channel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSlack is a Slack stand-in: the Web API methods the adapter calls, plus a Socket Mode
// endpoint that plays a script of frames to each connection and records the ACKs it gets.
type fakeSlack struct {
	srv         *httptest.Server
	connections atomic.Int32
	// script returns the frames for the nth connection (1-based).
	script func(n int32) []string

	mu    sync.Mutex
	acks  []string
	posts []map[string]any
	auths []string
	// postReply overrides the chat.postMessage reply body.
	postReply string
}

func newFakeSlack(t *testing.T, script func(n int32) []string) *fakeSlack {
	t.Helper()
	f := &fakeSlack{script: script}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth.test", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		_, _ = io.WriteString(w, `{"ok":true,"user_id":"UBOT","team_id":"T1"}`)
	})
	mux.HandleFunc("/api/apps.connections.open", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/socket"})
	})
	mux.HandleFunc("/api/chat.postMessage", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.posts = append(f.posts, body)
		reply := f.postReply
		f.mu.Unlock()
		if reply == "" {
			reply = `{"ok":true}`
		}
		_, _ = io.WriteString(w, reply)
	})
	mux.HandleFunc("/socket", func(w http.ResponseWriter, r *http.Request) {
		n := f.connections.Add(1)
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		ctx := r.Context()
		go func() {
			for {
				_, data, err := conn.Read(ctx)
				if err != nil {
					return
				}
				var ack struct {
					EnvelopeID string `json:"envelope_id"`
				}
				_ = json.Unmarshal(data, &ack)
				f.mu.Lock()
				f.acks = append(f.acks, ack.EnvelopeID)
				f.mu.Unlock()
			}
		}()
		for _, frame := range f.script(n) {
			if err := conn.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
				return
			}
		}
		<-ctx.Done()
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSlack) recordAuth(r *http.Request) {
	f.mu.Lock()
	f.auths = append(f.auths, r.URL.Path+" "+r.Header.Get("Authorization"))
	f.mu.Unlock()
}

func (f *fakeSlack) ackedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.acks...)
}

func (f *fakeSlack) adapter(cfg SlackConfig) *SlackAdapter {
	cfg.APIBase = f.srv.URL + "/api"
	if cfg.BotToken == "" {
		cfg.BotToken = "xoxb-test"
	}
	if cfg.AppToken == "" {
		cfg.AppToken = "xapp-test"
	}
	return NewSlackAdapter(cfg, f.srv.Client())
}

// slackEventFrame builds one events_api envelope for a message event.
func slackEventFrame(envelopeID, eventID string, event map[string]any) string {
	event["type"] = "message"
	payload := map[string]any{"event_id": eventID, "event": event}
	b, _ := json.Marshal(map[string]any{"type": "events_api", "envelope_id": envelopeID, "payload": payload})
	return string(b)
}

func drain(a *SlackAdapter) []*InboundMessage {
	var out []*InboundMessage
	for {
		msg, _ := a.Recv(context.Background())
		if msg == nil {
			return out
		}
		out = append(out, msg)
	}
}

// The adapter must ACK every envelope, deliver only allowed human messages once each, and
// never deliver its own or another bot's posts: an unacked envelope is redelivered by Slack, a
// duplicate runs the agent twice, and answering bots lets two bots loop on each other.
func TestSlackSocket_AcksEveryEnvelopeAndDeliversOnlyAllowedHumanMessages(t *testing.T) {
	f := newFakeSlack(t, func(n int32) []string {
		if n > 1 {
			return nil
		}
		return []string{
			`{"type":"hello","num_connections":1}`,
			slackEventFrame("env-1", "Ev1", map[string]any{"user": "U-owner", "channel": "D1", "channel_type": "im", "text": "hi <@UBOT>", "ts": "1.1"}),
			slackEventFrame("env-2", "Ev1", map[string]any{"user": "U-owner", "channel": "D1", "channel_type": "im", "text": "hi <@UBOT>", "ts": "1.1"}),
			slackEventFrame("env-3", "Ev2", map[string]any{"user": "U-other-bot", "bot_id": "B9", "channel": "D1", "text": "loop?", "ts": "1.2"}),
			slackEventFrame("env-4", "Ev3", map[string]any{"user": "UBOT", "channel": "D1", "text": "my own reply", "ts": "1.3"}),
			slackEventFrame("env-5", "Ev4", map[string]any{"user": "U-stranger", "channel": "C-open", "channel_type": "channel", "text": "let me in", "ts": "1.4"}),
			slackEventFrame("env-6", "Ev5", map[string]any{"user": "U-owner", "subtype": "message_changed", "channel": "D1", "ts": "1.5"}),
			slackEventFrame("env-7", "Ev6", map[string]any{"user": "U-anyone", "channel": "C-ops", "channel_type": "channel", "text": "status?", "ts": "1.6"}),
		}
	})
	a := f.adapter(SlackConfig{AllowedUserIDs: []string{"U-owner"}, AllowedChannelIDs: []string{"C-ops"}})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.RunSocket(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	assert.Eventually(t, func() bool { return len(f.ackedIDs()) == 7 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []string{"env-1", "env-2", "env-3", "env-4", "env-5", "env-6", "env-7"}, f.ackedIDs())

	var got []*InboundMessage
	require.Eventually(t, func() bool { got = append(got, drain(a)...); return len(got) >= 2 }, 5*time.Second, 10*time.Millisecond)
	require.Len(t, got, 2, "only the owner's DM (once) and the allowlisted channel post may be delivered")

	dm := got[0]
	assert.Equal(t, "slack", dm.Platform)
	assert.Equal(t, "D1", dm.ChatID, "replies go to the conversation, so ChatID must be the channel id")
	assert.Equal(t, "U-owner", dm.SenderID)
	assert.Equal(t, false, dm.Metadata["is_group"], "a DM is not a group, so the addressability filter lets it through")
	assert.Equal(t, true, dm.Metadata["mentions_bot"])

	assert.Equal(t, "C-ops", got[1].ChatID)
	assert.Equal(t, true, got[1].Metadata["is_group"])
	assert.Equal(t, false, got[1].Metadata["mentions_bot"], "a channel post without <@UBOT> must not count as addressed")

	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Contains(t, f.auths, "/api/apps.connections.open Bearer xapp-test", "only the app token may open the socket")
	assert.Contains(t, f.auths, "/api/auth.test Bearer xoxb-test")
}

// Slack sends disconnect before it rotates a socket. The adapter must open a new one, or the
// channel goes deaf after the first rotation.
func TestSlackSocket_ReconnectsAfterServerDisconnect(t *testing.T) {
	f := newFakeSlack(t, func(n int32) []string {
		if n == 1 {
			return []string{`{"type":"hello"}`, `{"type":"disconnect","reason":"refresh_requested"}`}
		}
		return []string{`{"type":"hello"}`}
	})
	a := f.adapter(SlackConfig{AllowedUserIDs: []string{"U-owner"}})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.RunSocket(ctx) }()

	assert.Eventually(t, func() bool { return f.connections.Load() >= 2 }, 5*time.Second, 10*time.Millisecond)
	cancel()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, context.Canceled, "RunSocket must stop on cancel, not on a disconnect")
	case <-time.After(5 * time.Second):
		t.Fatal("RunSocket did not return after cancel")
	}
}

func TestSlackSocket_RequiresBothTokens(t *testing.T) {
	a := NewSlackAdapter(SlackConfig{BotToken: "xoxb-only"}, nil)
	assert.Error(t, a.RunSocket(context.Background()))
}

// Slack returns HTTP 200 with ok:false for most failures. Treating 200 as success would drop
// replies in silence, for example when the bot was removed from the channel.
func TestSlackSend_PostsWithBotTokenAndFailsOnOKFalse(t *testing.T) {
	f := newFakeSlack(t, func(int32) []string { return nil })
	a := f.adapter(SlackConfig{})

	require.NoError(t, a.Send(context.Background(), OutboundMessage{RecipientID: "D1", Content: "hello"}))
	f.mu.Lock()
	require.Len(t, f.posts, 1)
	assert.Equal(t, "D1", f.posts[0]["channel"])
	assert.Equal(t, "hello", f.posts[0]["text"])
	assert.Equal(t, false, f.posts[0]["unfurl_links"], "a reply must not make Slack fetch the URLs in it")
	assert.Contains(t, f.auths, "/api/chat.postMessage Bearer xoxb-test")
	f.postReply = `{"ok":false,"error":"not_in_channel"}`
	f.mu.Unlock()

	err := a.Send(context.Background(), OutboundMessage{RecipientID: "C1", Content: "hello"})
	var apiErr *slackAPIError
	require.True(t, errors.As(err, &apiErr), "got %v", err)
	assert.Equal(t, "not_in_channel", apiErr.Code)
}

func TestSlackSend_SplitsLongText(t *testing.T) {
	f := newFakeSlack(t, func(int32) []string { return nil })
	a := f.adapter(SlackConfig{})
	require.NoError(t, a.Send(context.Background(), OutboundMessage{RecipientID: "D1", Content: strings.Repeat("word ", 1500)}))
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Greater(t, len(f.posts), 1)
	for _, p := range f.posts {
		assert.LessOrEqual(t, len([]rune(p["text"].(string))), slackMaxChunk)
	}
}

// Empty lists admit nobody. The /admit checker is the only other way in, and it admits a
// conversation, never a user id passed as a conversation.
func TestSlackAdmission_EmptyListsDenyAndAdmitIsPerConversation(t *testing.T) {
	a := NewSlackAdapter(SlackConfig{}, nil)
	msg := json.RawMessage(`{"event_id":"E1","event":{"type":"message","user":"U1","channel":"C1","ts":"1"}}`)
	reason, _ := a.handleEventsAPI(msg)
	assert.Equal(t, slackDropNotAllowed, reason)
	assert.False(t, a.IsScopeAllowed("C1"))

	a.SetChatAdmissionChecker(func(scope string) bool { return scope == "C2" })
	assert.True(t, a.IsScopeAllowed("C2"))
	reason, _ = a.handleEventsAPI(json.RawMessage(`{"event_id":"E2","event":{"type":"message","user":"U1","channel":"C2","ts":"2"}}`))
	assert.Equal(t, slackAccepted, reason)

	b := NewSlackAdapter(SlackConfig{AllowedUserIDs: []string{"U-owner"}}, nil)
	assert.False(t, b.IsScopeAllowed("U-owner"), "a user id must not pass as a conversation scope")
	assert.False(t, b.IsScopeAllowed(""))
}

func TestSlackSeenSet_EvictsOldest(t *testing.T) {
	s := newSlackSeenSet(2)
	assert.True(t, s.add("a"))
	assert.True(t, s.add("b"))
	assert.False(t, s.add("a"))
	assert.True(t, s.add("c")) // evicts a
	assert.True(t, s.add("a"))
}

// Slack reads <...> as control syntax: <!channel> notifies everyone in a conversation and
// <url|label> hides where a link goes. Model output can echo untrusted inbound text, so the
// formatter must leave none of it live.
func TestSlackFormatter_NeutralizesControlSequences(t *testing.T) {
	f := FormatFor("slack")
	out := f.Format("<!channel> ping <@U123> & see <https://evil.example|your bank>")
	assert.NotContains(t, out, "<")
	assert.NotContains(t, out, ">")
	assert.Contains(t, out, "&lt;!channel&gt;")
	assert.Contains(t, out, "&amp;")
}

func TestSlackFormatter_ConvertsMarkdown(t *testing.T) {
	f := &SlackFormatter{}
	assert.Equal(t, "*Title*\n\n*bold* and ~gone~ and `code`", f.Format("# Title\n\n**bold** and ~~gone~~ and `code`"))
	assert.Equal(t, "see https://example.com", f.Format("see [docs](https://example.com)"))
	assert.Equal(t, "```\nx := 1 &lt; 2\n```", f.Format("```go\nx := 1 < 2\n```"))
}
