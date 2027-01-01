package channel

import "roboticus/internal/db"

// row maps an item to its delivery_queue row. Times are epoch ms.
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
		NextRetryAt:    db.EpochMs(item.NextRetryAt),
		LastError:      item.LastError,
		CreatedAt:      db.EpochMs(item.CreatedAt),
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
		NextRetryAt:    db.TimeFromEpochMs(r.NextRetryAt),
		CreatedAt:      db.TimeFromEpochMs(r.CreatedAt),
	}
	return item
}
