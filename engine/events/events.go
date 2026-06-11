package events

import (
	"context"
	"sync"
)

// Config lifecycle event types emitted by core.ConfigWatcher.
const (
	ConfigFileChanged    = "config.file_changed"
	ConfigValidateFailed = "config.validate_failed"
	ConfigChangeFailed   = "config.change_failed"
	ConfigChanged        = "config.changed"
)

// ChangeStatus classifies a config reload attempt.
type ChangeStatus string

const (
	StatusFileDetected     ChangeStatus = "file_detected"
	StatusValidationFailed ChangeStatus = "validation_failed"
	StatusRolledBack       ChangeStatus = "rolled_back"
	StatusApplied          ChangeStatus = "applied"
)

// ConfigChangePayload is the structured payload for config lifecycle events.
// Snapshots are opaque to avoid an import cycle with internal/core.
type ConfigChangePayload struct {
	Timestamp   int64        `json:"timestamp"`
	Status      ChangeStatus `json:"status"`
	Error       string       `json:"error,omitempty"`
	Fields      []string     `json:"fields,omitempty"`
	OldSnapshot any          `json:"old_snapshot,omitempty"`
	NewSnapshot any          `json:"new_snapshot,omitempty"`
}

// Event is a typed publish unit delivered to hub subscribers.
type Event struct {
	Type    string
	Payload any
}

// HandlerFunc receives published events. Errors are ignored by the hub; handlers
// should log or record failures themselves.
type HandlerFunc func(ctx context.Context, e Event) error

// Hub is the canonical in-process pub/sub surface for engine-level events.
// Dashboard, websocket, and audit adapters subscribe here.
type Hub struct {
	mu   sync.RWMutex
	subs map[string][]HandlerFunc
}

// NewHub creates an empty event hub.
func NewHub() *Hub {
	return &Hub{subs: make(map[string][]HandlerFunc)}
}

// SubscribeFunc registers a handler for a specific event type.
func (h *Hub) SubscribeFunc(eventType string, fn HandlerFunc) {
	if h == nil || eventType == "" || fn == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.subs[eventType] = append(h.subs[eventType], fn)
}

// Publish synchronously delivers an event to all handlers registered for its type.
func (h *Hub) Publish(eventType string, payload any) {
	if h == nil || eventType == "" {
		return
	}
	h.mu.RLock()
	handlers := append([]HandlerFunc(nil), h.subs[eventType]...)
	h.mu.RUnlock()

	e := Event{Type: eventType, Payload: payload}
	ctx := context.Background()
	for _, fn := range handlers {
		_ = fn(ctx, e)
	}
}
