package channel

import (
	"context"
	"time"
	"unicode/utf8"

	"kopos/internal/core"
)

// Adapter is the interface every channel implementation must satisfy.
// Adapters do exactly three things: parse inbound, call pipeline, format outbound.
type Adapter interface {
	PlatformName() string
	Recv(ctx context.Context) (*InboundMessage, error)
	Send(ctx context.Context, msg OutboundMessage) error
}

// InboundMessage is a normalized message received from any platform.
type InboundMessage struct {
	ID        string            `json:"id"`
	Platform  string            `json:"platform"`
	SenderID  string            `json:"sender_id"`
	ChatID    string            `json:"chat_id"`
	Content   string            `json:"content"`
	Timestamp time.Time         `json:"timestamp"`
	Media     []MediaAttachment `json:"media,omitempty"`
	Metadata  map[string]any    `json:"metadata,omitempty"`
	// SenderAuth is the sender-authentication result, set by the email adapter only. It is a typed
	// policy input and audit record, never message text, and it is never serialized because its
	// Header holds sender-influenced bytes. Nil means no check ran.
	SenderAuth *core.SenderAuthResult `json:"-"`
	// ApprovalPress is set when this event is a press of an approval button, not a message.
	// Content is empty then. The daemon decides it before any other inbound handling.
	ApprovalPress *ApprovalPress `json:"-"`
}

// OutboundMessage is a normalized message ready to send.
type OutboundMessage struct {
	Content     string            `json:"content"`
	RecipientID string            `json:"recipient_id"`
	Platform    string            `json:"platform"`
	Media       []MediaAttachment `json:"media,omitempty"`
	Metadata    map[string]any    `json:"metadata,omitempty"`
	// IdempotencyKey identifies this LOGICAL message, so an adapter can refuse to send the same one
	// twice. The delivery queue is honestly at-least-once: if adapter.Send succeeds but the process
	// dies before MarkDelivered, recovery re-queues the row for one more attempt, and only the
	// adapter is positioned to notice. Empty means no dedup is possible for this message.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// ApprovalID is the approval that authorised this message, when one did. The email adapter
	// binds it into the send ledger's payload hash. Empty means the message needed no approval.
	ApprovalID string `json:"approval_id,omitempty"`
	// ApprovalButtonsFor is the id of a pending approval this message asks about. A connector
	// that supports buttons (Slack, Telegram) adds Approve and Reject to it. Others ignore it,
	// and the typed answer still works. Not kept on a queued retry: the retry is text only.
	ApprovalButtonsFor string `json:"-"`
}

// MediaAttachment represents multimodal content.
type MediaAttachment struct {
	Type        MediaType `json:"type"`
	SourceURL   string    `json:"source_url,omitempty"`
	LocalPath   string    `json:"local_path,omitempty"`
	Filename    string    `json:"filename,omitempty"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes,omitempty"`
	Caption     string    `json:"caption,omitempty"`
	Data        []byte    `json:"data,omitempty"`
	TransportID string    `json:"transport_id,omitempty"`
}

// MediaType classifies attachment content.
type MediaType string

const maxPlatformBytes = 64

// SanitizePlatform strips control characters (runes < 32 except newline) from s
// and truncates the result to 64 bytes, respecting UTF-8 boundaries.
func SanitizePlatform(s string) string {
	buf := make([]rune, 0, len(s))
	for _, r := range s {
		if r < 32 && r != '\n' {
			continue
		}
		buf = append(buf, r)
	}
	out := string(buf)
	if len(out) > maxPlatformBytes {
		// Truncate to maxPlatformBytes without splitting a multi-byte rune.
		out = out[:maxPlatformBytes]
		for !utf8.ValidString(out) {
			out = out[:len(out)-1]
		}
	}
	return out
}

// SanitizeInbound sanitizes the Platform field of an inbound message.
// Adapters should call this before returning messages to the pipeline.
func SanitizeInbound(msg *InboundMessage) {
	if msg != nil {
		msg.Platform = SanitizePlatform(msg.Platform)
	}
}

const (
	MediaImage    MediaType = "image"
	MediaAudio    MediaType = "audio"
	MediaVideo    MediaType = "video"
	MediaDocument MediaType = "document"
)
