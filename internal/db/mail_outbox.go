package db

import (
	"context"

	"github.com/rs/zerolog/log"
)

// MailOutbox is the durable dedup for outbound email (KOP-110 (#344)). It implements mail.SendLedger.
type MailOutbox struct{ store *Store }

// NewMailOutbox returns the outbox, or nil for a nil store so the caller wires nothing rather than a
// ledger that silently answers "not a duplicate" to everything.
func NewMailOutbox(store *Store) *MailOutbox {
	if store == nil {
		return nil
	}
	return &MailOutbox{store: store}
}

// ClaimSend wins or loses the claim in ONE statement.
//
// INSERT ... ON CONFLICT DO NOTHING, with rows-affected as the verdict: there is no read-then-write
// window for a second sender to slip through, which a SELECT-then-INSERT would leave wide open on
// exactly the concurrent path this is for.
func (o *MailOutbox) ClaimSend(ctx context.Context, key, recipient string) (bool, error) {
	res, err := o.store.ExecContext(ctx,
		`INSERT INTO mail_outbox (idempotency_key, recipient) VALUES (?, ?)
		 ON CONFLICT(idempotency_key) DO NOTHING`, key, recipient)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ReleaseSend drops a claim whose send failed, so the retry is not locked out by its own failed
// attempt. A failure to release is logged rather than returned: the send has already failed and is
// being reported to the caller, and turning a cleanup miss into a second error would bury it.
func (o *MailOutbox) ReleaseSend(ctx context.Context, key string) {
	if _, err := o.store.ExecContext(ctx,
		`DELETE FROM mail_outbox WHERE idempotency_key = ?`, key); err != nil {
		log.Warn().Err(err).Str("key", key).
			Msg("mail outbox: failed to release the claim for a send that did not go out; a legitimate retry of this message will be suppressed")
	}
}
