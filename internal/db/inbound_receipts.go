package db

import (
	"context"
	"strings"
)

// InboundReceiptRepository owns durable channel message idempotency claims.
type InboundReceiptRepository struct {
	q Querier
}

// NewInboundReceiptRepository creates an inbound receipt repository.
func NewInboundReceiptRepository(q Querier) *InboundReceiptRepository {
	return &InboundReceiptRepository{q: q}
}

// ClaimInboundMessage records a platform message identity before pipeline work.
// It returns false when the message was already seen and should not run again.
func (r *InboundReceiptRepository) ClaimInboundMessage(ctx context.Context, platform, chatID, messageID string) (bool, error) {
	platform = strings.TrimSpace(platform)
	chatID = strings.TrimSpace(chatID)
	messageID = strings.TrimSpace(messageID)
	if platform == "" || chatID == "" || messageID == "" {
		return true, nil
	}

	res, err := r.q.ExecContext(ctx,
		`INSERT OR IGNORE INTO inbound_message_receipts (platform, chat_id, message_id)
		 VALUES (?, ?, ?)`,
		platform, chatID, messageID,
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected > 0 {
		return true, nil
	}

	_, err = r.q.ExecContext(ctx,
		`UPDATE inbound_message_receipts
		 SET delivery_count = delivery_count + 1,
		     last_seen_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
		 WHERE platform = ? AND chat_id = ? AND message_id = ?`,
		platform, chatID, messageID,
	)
	return false, err
}
