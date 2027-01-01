// Package maildb adapts the db mail stores to the interfaces the mail package declares. It is the
// only package that imports both, so db stores rows it owns and mail never imports db (KOP-452).
package maildb

import (
	"context"
	"fmt"

	"roboticus/internal/db"
	"roboticus/internal/mail"
)

var (
	_ mail.SendLedger  = (*Ledger)(nil)
	_ mail.ThreadStore = (*Threads)(nil)
)

// Ledger is the durable send ledger: db.MailOutbox seen as a mail.SendLedger.
type Ledger struct{ outbox *db.MailOutbox }

// NewLedger returns the ledger, or nil for a nil store. Check the result for nil before you wire
// it: a nil *Ledger in a mail.SendLedger is a non-nil interface.
func NewLedger(store *db.Store) *Ledger {
	outbox := db.NewMailOutbox(store)
	if outbox == nil {
		return nil
	}
	return &Ledger{outbox: outbox}
}

// ClaimSend maps the db verdict to the mail verdict. A verdict this adapter does not know is an
// error and reads as a duplicate, so it can never send.
func (l *Ledger) ClaimSend(ctx context.Context, key, recipient, payloadHash string) (mail.ClaimStatus, error) {
	verdict, err := l.outbox.ClaimSend(ctx, key, recipient, payloadHash)
	if err != nil {
		return mail.ClaimDuplicate, err
	}
	switch verdict {
	case db.MailClaimWon:
		return mail.ClaimWon, nil
	case db.MailClaimDuplicate:
		return mail.ClaimDuplicate, nil
	case db.MailClaimPayloadMismatch:
		return mail.ClaimPayloadMismatch, nil
	}
	return mail.ClaimDuplicate, fmt.Errorf("unknown mail claim verdict %d for key %q", verdict, key)
}

// RecordOutcome maps the mail outcome to the stored value. An outcome with no stored value is an
// error: db SQL reads these values, so free text would silently change what it keeps or re-takes.
func (l *Ledger) RecordOutcome(ctx context.Context, key, outcome, detail string) error {
	stored, ok := map[string]string{
		mail.OutcomeClaimed:  db.MailOutcomeClaimed,
		mail.OutcomeReleased: db.MailOutcomeReleased,
		mail.OutcomeSent:     db.MailOutcomeSent,
		mail.OutcomeUnknown:  db.MailOutcomeUnknown,
	}[outcome]
	if !ok {
		return fmt.Errorf("unknown mail outcome %q for key %q", outcome, key)
	}
	return l.outbox.RecordOutcome(ctx, key, stored, detail)
}

// Threads is the durable thread model of one account: db.MailMessages seen as a mail.ThreadStore.
type Threads struct{ messages *db.MailMessages }

// NewThreads returns the thread store of one account, or nil for a nil store. "" and
// core.EmailPrimaryAccountName both select the primary account. Check the result for nil before
// you wire it, as for NewLedger.
func NewThreads(store *db.Store, account string) *Threads {
	messages := db.NewMailMessages(store)
	if messages == nil {
		return nil
	}
	return &Threads{messages: messages.ForAccount(account)}
}

// RecordMessage keeps the first record for a Message-ID and ignores repeats.
func (t *Threads) RecordMessage(ctx context.Context, rec mail.MessageRecord) error {
	return t.messages.RecordMessage(ctx, db.MailMessageRow{
		MessageID:     rec.MessageID,
		ThreadID:      rec.ThreadID,
		Direction:     string(rec.Direction),
		Correspondent: rec.Correspondent,
		InReplyTo:     rec.InReplyTo,
		References:    rec.References,
		Subject:       rec.Subject,
	})
}

// LatestWith returns the newest message to or from the correspondent.
func (t *Threads) LatestWith(ctx context.Context, correspondent string) (mail.MessageRecord, bool, error) {
	row, ok, err := t.messages.LatestWith(ctx, correspondent)
	if err != nil || !ok {
		return mail.MessageRecord{}, ok, err
	}
	return mail.MessageRecord{
		MessageID:     row.MessageID,
		ThreadID:      row.ThreadID,
		Direction:     mail.Direction(row.Direction),
		Correspondent: row.Correspondent,
		InReplyTo:     row.InReplyTo,
		References:    row.References,
		Subject:       row.Subject,
	}, true, nil
}
