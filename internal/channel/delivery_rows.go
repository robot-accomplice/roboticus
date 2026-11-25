package channel

import (
	"time"

	"kopos/internal/db"
)

// row maps an item to its delivery_queue row. Times are RFC3339 UTC text.
func (item *DeliveryItem) row() db.DeliveryRow {
	return db.DeliveryRow{
		ID:             item.ID,
		Channel:        item.Channel,
		RecipientID:    item.RecipientID,
		Content:        item.Content,
		IdempotencyKey: item.IdempotencyKey,
		Status:         item.Status.dbValue(),
		Attempts:       item.Attempts,
		MaxAttempts:    item.MaxAttempts,
		NextRetryAt:    item.NextRetryAt.UTC().Format(time.RFC3339),
		LastError:      item.LastError,
		CreatedAt:      item.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// itemFromRow is the inverse of row.
func itemFromRow(r db.DeliveryRow) *DeliveryItem {
	item := &DeliveryItem{
		ID:             r.ID,
		Channel:        r.Channel,
		RecipientID:    r.RecipientID,
		Content:        r.Content,
		IdempotencyKey: r.IdempotencyKey,
		Status:         parseDeliveryStatus(r.Status),
		Attempts:       r.Attempts,
		MaxAttempts:    r.MaxAttempts,
		LastError:      r.LastError,
	}
	item.NextRetryAt, _ = time.Parse(time.RFC3339, r.NextRetryAt)
	item.CreatedAt, _ = time.Parse(time.RFC3339, r.CreatedAt)
	return item
}
