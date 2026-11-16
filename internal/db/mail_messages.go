package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"kopos/internal/mail"
)

// MailMessages is the durable thread model (KOP-293 gap 4). It implements mail.ThreadStore, so a
// reply threads after a restart.
type MailMessages struct{ store *Store }

// NewMailMessages returns the store, or nil for a nil store. The mail service then keeps its
// in-memory default, which threads until the next restart.
func NewMailMessages(store *Store) *MailMessages {
	if store == nil {
		return nil
	}
	return &MailMessages{store: store}
}

// RecordMessage keeps the first record for a Message-ID. A repeat is ignored, so a message read
// twice does not become the newest message with its correspondent.
func (m *MailMessages) RecordMessage(ctx context.Context, rec mail.MessageRecord) error {
	_, err := m.store.ExecContext(ctx,
		`INSERT OR IGNORE INTO mail_messages
		   (message_id, thread_id, direction, correspondent, in_reply_to, refs, subject)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		rec.MessageID, rec.ThreadID, string(rec.Direction), rec.Correspondent,
		rec.InReplyTo, strings.Join(rec.References, " "), rec.Subject)
	return err
}

// LatestWith returns the newest message to or from the correspondent. rowid breaks a tie inside
// one second, because created_at has one-second resolution.
func (m *MailMessages) LatestWith(ctx context.Context, correspondent string) (mail.MessageRecord, bool, error) {
	var rec mail.MessageRecord
	var direction, refs string
	err := m.store.QueryRowContext(ctx,
		`SELECT message_id, thread_id, direction, correspondent, in_reply_to, refs, subject
		   FROM mail_messages WHERE correspondent = ?
		  ORDER BY created_at DESC, rowid DESC LIMIT 1`, correspondent).
		Scan(&rec.MessageID, &rec.ThreadID, &direction, &rec.Correspondent, &rec.InReplyTo, &refs, &rec.Subject)
	if errors.Is(err, sql.ErrNoRows) {
		return mail.MessageRecord{}, false, nil
	}
	if err != nil {
		return mail.MessageRecord{}, false, err
	}
	rec.Direction = mail.Direction(direction)
	rec.References = strings.Fields(refs)
	return rec, true, nil
}
