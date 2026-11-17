package channel

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A person who writes in a thread expects the answer in that thread. If the inbound thread_ts is
// lost, the reply lands in the channel and interrupts everyone in it.
func TestSlackInbound_KeepsThreadTS(t *testing.T) {
	a := NewSlackAdapter(SlackConfig{AllowedChannelIDs: []string{"C1"}}, nil)
	reason, _ := a.handleEventsAPI(json.RawMessage(`{"event_id":"E1","event":{"type":"message","user":"U1","channel":"C1","ts":"2.0","thread_ts":"1.0"}}`))
	require.Equal(t, slackAccepted, reason)
	reason, _ = a.handleEventsAPI(json.RawMessage(`{"event_id":"E2","event":{"type":"message","user":"U1","channel":"C1","ts":"3.0"}}`))
	require.Equal(t, slackAccepted, reason)

	msgs := drain(a)
	require.Len(t, msgs, 2)
	assert.Equal(t, "1.0", msgs[0].Metadata[MetaThreadTS])
	_, set := msgs[1].Metadata[MetaThreadTS]
	assert.False(t, set, "a top-level message must not get a thread_ts")
}

// Every chunk of a long reply must go to the same thread. One chunk at top level would split the
// answer between the thread and the channel.
func TestSlackSend_EveryChunkGoesToTheThread(t *testing.T) {
	f := newFakeSlack(t, func(int32) []string { return nil })
	a := f.adapter(SlackConfig{})
	require.NoError(t, a.Send(context.Background(), OutboundMessage{
		RecipientID: "C1", Content: strings.Repeat("word ", 1500),
		Metadata: map[string]any{MetaThreadTS: "1.0"},
	}))
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Greater(t, len(f.posts), 1)
	for i, p := range f.posts {
		assert.Equal(t, "1.0", p["thread_ts"], "chunk %d", i)
	}
}

func TestSlackSend_NoThreadTSPostsAtTopLevel(t *testing.T) {
	f := newFakeSlack(t, func(int32) []string { return nil })
	require.NoError(t, f.adapter(SlackConfig{}).Send(context.Background(), OutboundMessage{RecipientID: "C1", Content: "hi"}))
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.posts, 1)
	_, set := f.posts[0]["thread_ts"]
	assert.False(t, set)
}

// SendReplyTo is the path the daemon uses to answer an inbound message. It must carry the
// thread to the adapter; SendReply has no inbound message and must not invent one.
func TestRouterSendReplyTo_CarriesThreadTS(t *testing.T) {
	r := NewRouter(NewDeliveryQueue(nil))
	m := &mockAdapter{name: "slack"}
	r.Register(m)

	in := InboundMessage{Platform: "slack", ChatID: "C1", Metadata: map[string]any{MetaThreadTS: "1.0"}}
	require.NoError(t, r.SendReplyTo(context.Background(), in, "hi"))
	require.NoError(t, r.SendReply(context.Background(), "slack", "C1", "hi"))

	require.Len(t, m.sent, 2)
	assert.Equal(t, "C1", m.sent[0].RecipientID)
	assert.Equal(t, "1.0", m.sent[0].Metadata[MetaThreadTS])
	_, set := m.sent[1].Metadata[MetaThreadTS]
	assert.False(t, set)
}
