package db

import (
	"context"
	"fmt"
	"time"
)

// X402PaymentsRepository records authorized autonomous x402 micropayments and
// sums recent spend for the treasury budget gates. Because the x402 path only
// signs an authorization (settlement is server-side), this ledger is the ONLY
// record of outgoing spend — and the RCA trail for autonomous money movement
// (Rule 14). Spend is counted at authorization: conservative, so a budget can
// never be exceeded by racing authorizations that have not settled yet.
type X402PaymentsRepository struct {
	q Querier
}

// NewX402PaymentsRepository creates an x402 spend-ledger repository.
func NewX402PaymentsRepository(q Querier) *X402PaymentsRepository {
	return &X402PaymentsRepository{q: q}
}

// RecordPayment appends one authorized payment (amount in integer cents). It is
// a single short INSERT to keep the lock hold on the contended state.db minimal.
func (r *X402PaymentsRepository) RecordPayment(ctx context.Context, amountCents int64, recipient string) error {
	now := time.Now().UTC()
	// Collision-proof random ID. A time-based id (UnixNano) duplicates when two
	// payments are recorded within one clock tick — real on coarse-resolution
	// clocks (Windows), where it tripped the UNIQUE(id) constraint. created_at
	// below carries the time for the window query.
	id := fmt.Sprintf("x402-%s", NewID())
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO x402_payments (id, amount_cents, recipient, created_at) VALUES (?, ?, ?, ?)`,
		id, amountCents, recipient, now.Format(time.RFC3339Nano),
	)
	return err
}

// SumSince returns the total authorized spend in cents since the cutoff time.
// The cutoff is formatted identically to the stored timestamps (RFC3339Nano,
// UTC) so the indexed range comparison is correct.
func (r *X402PaymentsRepository) SumSince(ctx context.Context, since time.Time) (int64, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(amount_cents), 0) FROM x402_payments WHERE created_at > ?`,
		since.UTC().Format(time.RFC3339Nano),
	)
	var total int64
	err := row.Scan(&total)
	return total, err
}
