package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// The stored outcome values of mail_outbox. db owns them because its own SQL reads them: ClaimSend
// re-takes only a released claim, and hygiene keeps an unknown outcome for review. maildb maps the
// mail package's outcomes to these.
const (
	MailOutcomeClaimed  = "claimed"
	MailOutcomeReleased = "released"
	MailOutcomeSent     = "sent"
	MailOutcomeUnknown  = "unknown"
)

// MailClaim is the verdict of ClaimSend.
type MailClaim int

const (
	// MailClaimDuplicate is the zero value, so an error path never reads as a win.
	MailClaimDuplicate MailClaim = iota
	MailClaimWon
	MailClaimPayloadMismatch
)

// MailOutbox is the durable dedup for outbound email (KOP-110 (#344)). maildb.Ledger adapts it to
// mail.SendLedger.
type MailOutbox struct{ store *Store }

// NewMailOutbox returns the outbox, or nil for a nil store so the caller wires nothing rather than a
// ledger that silently answers "not a duplicate" to everything.
func NewMailOutbox(store *Store) *MailOutbox {
	if store == nil {
		return nil
	}
	return &MailOutbox{store: store}
}

// ClaimSend wins or loses the claim in ONE statement, then classifies a loss.
//
// INSERT ... ON CONFLICT with rows-affected as the verdict: there is no read-then-write window for
// a second sender to slip through, which a SELECT-then-INSERT would leave wide open on exactly the
// concurrent path this is for. The conflict branch re-takes a RELEASED claim (the earlier send
// provably never went out) but only for the same payload, so a released key cannot be reused for
// different content either.
//
// The SELECT afterwards only labels a loss as duplicate or mismatch. It cannot let a second sender
// through, because that decision was already made atomically by the INSERT.
func (o *MailOutbox) ClaimSend(ctx context.Context, key, recipient, payloadHash string) (MailClaim, error) {
	res, err := o.store.ExecContext(ctx,
		`INSERT INTO mail_outbox (idempotency_key, recipient, payload_hash, outcome, outcome_at)
		 VALUES (?, ?, ?, ?, datetime('now'))
		 ON CONFLICT(idempotency_key) DO UPDATE SET
		   recipient = excluded.recipient, outcome = excluded.outcome, outcome_detail = NULL,
		   outcome_at = excluded.outcome_at, created_at = datetime('now')
		 WHERE mail_outbox.outcome = ? AND mail_outbox.payload_hash = excluded.payload_hash`,
		key, recipient, payloadHash, MailOutcomeClaimed, MailOutcomeReleased)
	if err != nil {
		return MailClaimDuplicate, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return MailClaimDuplicate, err
	}
	if n > 0 {
		return MailClaimWon, nil
	}

	var stored sql.NullString
	err = o.store.QueryRowContext(ctx,
		`SELECT payload_hash FROM mail_outbox WHERE idempotency_key = ?`, key).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		// Pruned between the INSERT and this read. Not a duplicate we can vouch for, and not a win:
		// fail so the caller stops rather than guessing.
		return MailClaimDuplicate, fmt.Errorf("claim for key %q vanished while being classified", key)
	}
	if err != nil {
		return MailClaimDuplicate, err
	}
	// A claim from before payload binding has no hash to compare. See migration 104.
	if stored.Valid && stored.String != "" && stored.String != payloadHash {
		return MailClaimPayloadMismatch, nil
	}
	return MailClaimDuplicate, nil
}

// RecordOutcome writes what became of a claim. A missing row is an error, not a no-op: an outcome
// that lands nowhere is the silent loss this record exists to prevent.
func (o *MailOutbox) RecordOutcome(ctx context.Context, key, outcome, detail string) error {
	res, err := o.store.ExecContext(ctx,
		`UPDATE mail_outbox SET outcome = ?, outcome_detail = ?, outcome_at = datetime('now')
		 WHERE idempotency_key = ?`, outcome, detail, key)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("no mail_outbox row for key %q to record outcome %q", key, outcome)
	}
	return nil
}
