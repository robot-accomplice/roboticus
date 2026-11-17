package db

import (
	"context"
	"database/sql"
	"errors"
)

// ErrNoRowsAffected indicates an update/delete matched no rows.
var ErrNoRowsAffected = errors.New("no rows affected")

// ServiceRequestRow represents a row in the service_requests table.
type ServiceRequestRow struct {
	ID             string
	ServiceID      string
	Requester      string
	Status         string
	QuotedAmount   float64
	Currency       string
	Recipient      string
	ParametersJSON string
}

// ServiceRequestsRepository handles service request persistence.
type ServiceRequestsRepository struct {
	q Querier
}

// NewServiceRequestsRepository creates a service requests repository.
func NewServiceRequestsRepository(q Querier) *ServiceRequestsRepository {
	return &ServiceRequestsRepository{q: q}
}

// Create inserts a new service request.
func (r *ServiceRequestsRepository) Create(ctx context.Context, row ServiceRequestRow) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO service_requests (id, service_id, requester, status, quoted_amount, currency, recipient, parameters_json, quote_expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, datetime('now', '+1 hour'))`,
		row.ID, row.ServiceID, row.Requester, row.Status, row.QuotedAmount,
		row.Currency, row.Recipient, row.ParametersJSON)
	return err
}

// List returns recent service requests as maps (for API formatting).
func (r *ServiceRequestsRepository) List(ctx context.Context, limit int) ([]map[string]any, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, service_id, requester, status, quoted_amount, currency, created_at
		 FROM service_requests ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []map[string]any
	for rows.Next() {
		var id, svcID, requester, status, currency, created string
		var amount float64
		if err := rows.Scan(&id, &svcID, &requester, &status, &amount, &currency, &created); err != nil {
			continue
		}
		result = append(result, map[string]any{
			"id": id, "service_id": svcID, "requester": requester,
			"status": status, "quoted_amount": amount, "currency": currency, "created_at": created,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// Get returns a single service request by ID.
func (r *ServiceRequestsRepository) Get(ctx context.Context, id string) (map[string]any, error) {
	var svcID, requester, status, currency, created string
	var amount float64
	row := r.q.QueryRowContext(ctx,
		`SELECT service_id, requester, status, quoted_amount, currency, created_at
		 FROM service_requests WHERE id = ?`, id)
	if err := row.Scan(&svcID, &requester, &status, &amount, &currency, &created); err != nil {
		return nil, err
	}
	return map[string]any{
		"id": id, "service_id": svcID, "requester": requester,
		"status": status, "quoted_amount": amount, "currency": currency, "created_at": created,
	}, nil
}

// ListServiceIDs returns distinct service IDs.
func (r *ServiceRequestsRepository) ListServiceIDs(ctx context.Context) ([]map[string]string, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT DISTINCT service_id FROM service_requests WHERE service_id IS NOT NULL AND service_id != ''`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []map[string]string
	for rows.Next() {
		var svcID string
		if err := rows.Scan(&svcID); err != nil {
			continue
		}
		result = append(result, map[string]string{"service_id": svcID})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// ListByServicePattern returns service requests matching a service_id LIKE pattern.
func (r *ServiceRequestsRepository) ListByServicePattern(ctx context.Context, pattern string, limit int) ([]map[string]any, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, service_id, status, quoted_amount, currency, created_at
		 FROM service_requests WHERE service_id LIKE ?
		 ORDER BY created_at DESC LIMIT ?`, pattern, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []map[string]any
	for rows.Next() {
		var id, svcID, status, currency, created string
		var amount float64
		if err := rows.Scan(&id, &svcID, &status, &amount, &currency, &created); err != nil {
			continue
		}
		result = append(result, map[string]any{
			"id": id, "service_id": svcID, "status": status,
			"amount": amount, "currency": currency, "created_at": created,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// ErrStatusChanged indicates a compare-and-set lost: the row exists but is no longer in the
// status the caller read, so a concurrent writer moved it first.
var ErrStatusChanged = errors.New("service request status changed concurrently")

// ServiceTransitionState is what the transition guard reads before it decides.
type ServiceTransitionState struct {
	Status          string
	QuotedAmount    float64
	Recipient       string
	PaymentTxHash   string
	QuoteExpired    bool // computed in SQL, so the clock and the stored format always agree
	PaymentVerified bool // payment_verified_at is set
}

// TransitionState reads the guard inputs for one request. A missing row is ErrNoRowsAffected.
func (r *ServiceRequestsRepository) TransitionState(ctx context.Context, id string) (ServiceTransitionState, error) {
	var st ServiceTransitionState
	var expired, verified int
	err := r.q.QueryRowContext(ctx,
		`SELECT status, quoted_amount, recipient, COALESCE(payment_tx_hash, ''),
		        CASE WHEN datetime(quote_expires_at) <= datetime('now') THEN 1 ELSE 0 END,
		        CASE WHEN payment_verified_at IS NOT NULL THEN 1 ELSE 0 END
		   FROM service_requests WHERE id = ?`, id).
		Scan(&st.Status, &st.QuotedAmount, &st.Recipient, &st.PaymentTxHash, &expired, &verified)
	if errors.Is(err, sql.ErrNoRows) {
		return st, ErrNoRowsAffected
	}
	st.QuoteExpired = expired == 1
	st.PaymentVerified = verified == 1
	return st, err
}

// TxHashUsedElsewhere reports whether another request already claims this payment tx hash.
// One on-chain payment must not pay for two requests.
func (r *ServiceRequestsRepository) TxHashUsedElsewhere(ctx context.Context, txHash, id string) (bool, error) {
	var n int
	err := r.q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM service_requests WHERE lower(payment_tx_hash) = lower(?) AND id != ?`,
		txHash, id).Scan(&n)
	return n > 0, err
}

// ServiceTransitionEvidence is the lifecycle evidence written with a status change. Empty
// fields leave the stored value unchanged.
type ServiceTransitionEvidence struct {
	PaymentTxHash string
	PaidAmount    float64 // written only when the target is payment_verified
	FailureReason string
}

// CompareAndSetStatus moves a request from one status to another only if it is still in the
// from status. It is the ONLY writer of payment evidence. A missing row is ErrNoRowsAffected;
// a row in another status is ErrStatusChanged.
func (r *ServiceRequestsRepository) CompareAndSetStatus(ctx context.Context, id, from, to string, ev ServiceTransitionEvidence) error {
	res, err := r.q.ExecContext(ctx,
		`UPDATE service_requests
		    SET status = ?,
		        payment_tx_hash = CASE WHEN ? != '' THEN ? ELSE payment_tx_hash END,
		        paid_amount = CASE WHEN ? = 'payment_verified' THEN ? ELSE paid_amount END,
		        payment_verified_at = CASE WHEN ? = 'payment_verified' THEN datetime('now') ELSE payment_verified_at END,
		        failure_reason = CASE WHEN ? != '' THEN ? ELSE failure_reason END,
		        updated_at = datetime('now')
		  WHERE id = ? AND status = ?`,
		to,
		ev.PaymentTxHash, ev.PaymentTxHash,
		to, ev.PaidAmount,
		to,
		ev.FailureReason, ev.FailureReason,
		id, from)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 1 {
		return nil
	}
	if _, err := r.TransitionState(ctx, id); err != nil {
		return err
	}
	return ErrStatusChanged
}
