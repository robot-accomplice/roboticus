package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"roboticus/internal/core"
)

// MailMessageRow is one stored mail_messages row. Direction is the stored text ("inbound" or
// "outbound"); maildb maps it to the mail package's type.
type MailMessageRow struct {
	MessageID     string
	ThreadID      string
	Direction     string
	Correspondent string
	InReplyTo     string
	References    []string
	Subject       string
}

// MailMessages is the durable thread model (KOP-293 gap 4). maildb.Threads adapts it to
// mail.ThreadStore, so a reply threads after a restart. Each value reads and writes one account's
// rows (KOP-293 gap 2): the primary account is the empty name.
type MailMessages struct {
	store   *Store
	account string
}

// NewMailMessages returns the store, or nil for a nil store. The mail service then keeps its
// in-memory default, which threads until the next restart.
func NewMailMessages(store *Store) *MailMessages {
	if store == nil {
		return nil
	}
	return &MailMessages{store: store}
}

// ForAccount returns the store for one configured mail account. "" and
// core.EmailPrimaryAccountName both select the primary account.
func (m *MailMessages) ForAccount(name string) *MailMessages {
	if name == core.EmailPrimaryAccountName {
		name = ""
	}
	return &MailMessages{store: m.store, account: name}
}

// RecordMessage keeps the first record for a Message-ID. A repeat is ignored, so a message read
// twice does not become the newest message with its correspondent.
func (m *MailMessages) RecordMessage(ctx context.Context, rec MailMessageRow) error {
	_, err := m.store.ExecContext(ctx,
		`INSERT OR IGNORE INTO mail_messages
		   (account, message_id, thread_id, direction, correspondent, in_reply_to, refs, subject)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		m.account, rec.MessageID, rec.ThreadID, rec.Direction, rec.Correspondent,
		rec.InReplyTo, strings.Join(rec.References, " "), rec.Subject)
	return err
}

// LatestWith returns the newest message to or from the correspondent. rowid breaks a tie inside
// one second, because created_at has one-second resolution.
func (m *MailMessages) LatestWith(ctx context.Context, correspondent string) (MailMessageRow, bool, error) {
	var rec MailMessageRow
	var refs string
	err := m.store.QueryRowContext(ctx,
		`SELECT message_id, thread_id, direction, correspondent, in_reply_to, refs, subject
		   FROM mail_messages WHERE account = ? AND correspondent = ?
		  ORDER BY created_at DESC, rowid DESC LIMIT 1`, m.account, correspondent).
		Scan(&rec.MessageID, &rec.ThreadID, &rec.Direction, &rec.Correspondent, &rec.InReplyTo, &refs, &rec.Subject)
	if errors.Is(err, sql.ErrNoRows) {
		return MailMessageRow{}, false, nil
	}
	if err != nil {
		return MailMessageRow{}, false, err
	}
	rec.References = strings.Fields(refs)
	return rec, true, nil
}
