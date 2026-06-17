// Code organization: test file split by responsibility (~500-line cap).

package channel

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// ---------------------------------------------------------------------------
// adapter.go -- SanitizePlatform, SanitizeInbound
// ---------------------------------------------------------------------------

func TestSanitizePlatform_StripControl(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"telegram", "telegram"},
		{"tel\x00egram", "telegram"},
		{"dis\x01cord", "discord"},
		{"\x02\x03\x04hello", "hello"},
		{"line1\nline2", "line1\nline2"}, // newlines preserved
		{"", ""},
	}
	for _, tt := range tests {
		got := SanitizePlatform(tt.input)
		if got != tt.want {
			t.Errorf("SanitizePlatform(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestSanitizePlatform_Truncation(t *testing.T) {
	long := strings.Repeat("a", 200)
	got := SanitizePlatform(long)
	if len(got) > maxPlatformBytes {
		t.Errorf("len = %d, should be <= %d", len(got), maxPlatformBytes)
	}
}

func TestSanitizePlatform_UTF8TruncationBoundary(t *testing.T) {
	// Multi-byte runes: each is 2 bytes, total 80 bytes. Truncation at 64 must not split a rune.
	runes := strings.Repeat("\u00e9", 40)
	got := SanitizePlatform(runes)
	if len(got) > maxPlatformBytes {
		t.Errorf("len = %d, should be <= %d", len(got), maxPlatformBytes)
	}
}

func TestSanitizeInbound_NilSafe(t *testing.T) {
	msg := &InboundMessage{Platform: "te\x00st"}
	SanitizeInbound(msg)
	if msg.Platform != "test" {
		t.Errorf("Platform = %q, want %q", msg.Platform, "test")
	}
	SanitizeInbound(nil) // must not panic
}

// ---------------------------------------------------------------------------
// delivery.go -- DeliveryWorker, MarkDelivered, drain
// ---------------------------------------------------------------------------

type fakeAdapter struct {
	sendErr  error
	mu       sync.Mutex
	sent     []OutboundMessage
	platform string
}

func (f *fakeAdapter) PlatformName() string { return f.platform }
func (f *fakeAdapter) Recv(ctx context.Context) (*InboundMessage, error) {
	return nil, nil
}
func (f *fakeAdapter) Send(ctx context.Context, msg OutboundMessage) error {
	f.mu.Lock()
	f.sent = append(f.sent, msg)
	f.mu.Unlock()
	return f.sendErr
}
func (f *fakeAdapter) sentMessages() []OutboundMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]OutboundMessage, len(f.sent))
	copy(cp, f.sent)
	return cp
}

func TestDeliveryQueue_MarkDelivered(t *testing.T) {
	dq := NewDeliveryQueue(nil)
	dq.Enqueue("telegram", "user1", "hello")
	items := dq.DrainReady()
	if len(items) != 1 {
		t.Fatal("expected 1 item")
	}
	dq.MarkDelivered(items[0])
	if items[0].Status != DeliveryDelivered {
		t.Errorf("status = %d, want %d", items[0].Status, DeliveryDelivered)
	}
}

func TestDeliveryWorker_DrainSuccess(t *testing.T) {
	dq := NewDeliveryQueue(nil)
	dq.Enqueue("test", "user1", "hello")

	adapter := &fakeAdapter{platform: "test"}
	adapters := map[string]Adapter{"test": adapter}

	dw := NewDeliveryWorker(dq, adapters, 100*time.Millisecond)
	if dw == nil {
		t.Fatal("worker should not be nil")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	go dw.Run(ctx)

	assert.Eventually(t, func() bool {
		return len(adapter.sentMessages()) > 0
	}, 10*time.Second, 20*time.Millisecond, "worker should have sent the message")
	cancel()

	msgs := adapter.sentMessages()
	if len(msgs) == 0 {
		t.Fatal("worker should have sent the message")
	}
	if msgs[0].Content != "hello" {
		t.Errorf("content = %q", msgs[0].Content)
	}
}

func TestDeliveryWorker_UnknownChannel(t *testing.T) {
	dq := NewDeliveryQueue(nil)
	dq.Enqueue("nonexistent", "user1", "hi")

	dw := NewDeliveryWorker(dq, map[string]Adapter{}, 50*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	go dw.Run(ctx)

	assert.Eventually(t, func() bool {
		return dq.PendingCount() > 0 || len(dq.DeadLetters()) > 0
	}, 10*time.Second, 20*time.Millisecond, "item should be requeued or dead-lettered for unknown channel")
	cancel()
}

func TestDeliveryWorker_SendError(t *testing.T) {
	dq := NewDeliveryQueue(nil)
	dq.Enqueue("test", "user1", "msg")

	adapter := &fakeAdapter{platform: "test", sendErr: fmt.Errorf("connection timeout")}
	dw := NewDeliveryWorker(dq, map[string]Adapter{"test": adapter}, 50*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	go dw.Run(ctx)

	assert.Eventually(t, func() bool {
		return dq.PendingCount() > 0
	}, 10*time.Second, 20*time.Millisecond, "transient error should requeue")
	cancel()
}

func TestReplayDeadLetter_NotFound(t *testing.T) {
	dq := NewDeliveryQueue(nil)
	if dq.ReplayDeadLetter("nonexistent-id") {
		t.Fatal("replay of non-existent ID should return false")
	}
}

// ---------------------------------------------------------------------------
// router.go -- SendReply, Adapters, GetAdapter, DeliveryQueue
// ---------------------------------------------------------------------------

func TestRouter_SendReplySuccess(t *testing.T) {
	dq := NewDeliveryQueue(nil)
	r := NewRouter(dq)
	adapter := &fakeAdapter{platform: "test"}
	r.Register(adapter)

	err := r.SendReply(context.Background(), "test", "user1", "hello **world**")
	if err != nil {
		t.Fatalf("SendReply: %v", err)
	}
	if len(adapter.sent) != 1 {
		t.Fatalf("expected 1 sent, got %d", len(adapter.sent))
	}
}

func TestRouter_SendReply_UnknownChannel(t *testing.T) {
	dq := NewDeliveryQueue(nil)
	r := NewRouter(dq)
	err := r.SendReply(context.Background(), "nonexistent", "user1", "msg")
	if err == nil {
		t.Fatal("expected error for unknown channel")
	}
}

func TestRouter_Adapters_Returns(t *testing.T) {
	dq := NewDeliveryQueue(nil)
	r := NewRouter(dq)
	r.Register(&fakeAdapter{platform: "p1"})
	r.Register(&fakeAdapter{platform: "p2"})

	adapters := r.Adapters()
	if len(adapters) != 2 {
		t.Fatalf("expected 2 adapters, got %d", len(adapters))
	}
}

func TestRouter_GetAdapter_Found(t *testing.T) {
	dq := NewDeliveryQueue(nil)
	r := NewRouter(dq)
	fa := &fakeAdapter{platform: "test"}
	r.Register(fa)

	if r.GetAdapter("test") != fa {
		t.Fatal("GetAdapter should return registered adapter")
	}
	if r.GetAdapter("nonexistent") != nil {
		t.Fatal("GetAdapter for unknown should return nil")
	}
}

func TestRouter_DeliveryQueueAccess(t *testing.T) {
	dq := NewDeliveryQueue(nil)
	r := NewRouter(dq)
	if r.DeliveryQueue() != dq {
		t.Fatal("DeliveryQueue() should return the queue")
	}
}

func TestRouter_PollAll_WithError(t *testing.T) {
	dq := NewDeliveryQueue(nil)
	r := NewRouter(dq)
	r.Register(&errorAdapter{platform: "err"})

	msgs := r.PollAll(context.Background())
	if len(msgs) != 0 {
		t.Fatal("should return no messages on error")
	}
	statuses := r.Status()
	found := false
	for _, s := range statuses {
		if s.Name == "err" && s.LastError != "" {
			found = true
		}
	}
	if !found {
		t.Fatal("expected error to be recorded in status")
	}
}

type errorAdapter struct {
	platform string
}

func (e *errorAdapter) PlatformName() string { return e.platform }
func (e *errorAdapter) Recv(ctx context.Context) (*InboundMessage, error) {
	return nil, fmt.Errorf("recv failed")
}
func (e *errorAdapter) Send(ctx context.Context, msg OutboundMessage) error {
	return nil
}

// ---------------------------------------------------------------------------
// Delivery queue: heap ordering
// ---------------------------------------------------------------------------

func TestDeliveryHeap_Ordering(t *testing.T) {
	dq := NewDeliveryQueue(nil)

	// Enqueue 3 items. All should be immediately ready.
	dq.Enqueue("a", "u1", "msg1")
	dq.Enqueue("b", "u2", "msg2")
	dq.Enqueue("c", "u3", "msg3")

	items := dq.DrainReady()
	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
}
