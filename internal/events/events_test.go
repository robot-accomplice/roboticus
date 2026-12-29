package events

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHubPublishDispatchesToSubscribers(t *testing.T) {
	hub := NewHub()

	got := make(chan ConfigChangePayload, 1)
	hub.SubscribeFunc(ConfigChanged, func(_ context.Context, e Event) error {
		p, ok := e.Payload.(ConfigChangePayload)
		require.True(t, ok)
		got <- p
		return nil
	})

	payload := ConfigChangePayload{
		Timestamp: 1,
		Status:    StatusApplied,
		Fields:    []string{"agent"},
	}
	hub.Publish(ConfigChanged, payload)

	select {
	case p := <-got:
		assert.Equal(t, StatusApplied, p.Status)
		assert.Equal(t, []string{"agent"}, p.Fields)
	default:
		t.Fatal("expected subscriber to receive published event")
	}
}

func TestHubIgnoresNilReceiver(t *testing.T) {
	var hub *Hub
	assert.NotPanics(t, func() {
		hub.Publish(ConfigChanged, ConfigChangePayload{})
	})
}
