// Code organization: part of package walletstate, split from state.go by responsibility to honor the ~500-line cap.

package walletstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"kopos/internal/db"
)

// ErrTransitionRefused marks a service request transition that the guard
// refused: an illegal edge, a terminal source state, or missing payment proof.
// Every refusal is recorded in service_request_events.
var ErrTransitionRefused = errors.New("service request transition refused")

const (
	// paymentAmountTolerance matches the Rust original: a paid amount must equal
	// the server-side quote to within one micro-USDC.
	paymentAmountTolerance = 1e-6
	// maxTxHashLen bounds the stored proof; a longer value is not a tx hash.
	maxTxHashLen = 128
	// unspecifiedSource labels a transition whose caller did not say where it came from.
	unspecifiedSource = "unspecified"
)

// Service request statuses used by the transition guard.
const (
	StatusQuoted          = "quoted"
	StatusPending         = "pending"
	StatusInProgress      = "in_progress"
	StatusSubmitted       = "submitted"
	StatusPaymentVerified = "payment_verified"
	StatusFulfilled       = "fulfilled"
	StatusFailed          = "failed"
)

// allowedServiceTransitions maps a target status to the source statuses it may
// be entered from. A target that is not a key is refused. fulfilled and failed
// are terminal: no entry lists them as a source.
var allowedServiceTransitions = map[string][]string{
	StatusInProgress:      {StatusPending, StatusPaymentVerified, StatusSubmitted},
	StatusSubmitted:       {StatusInProgress},
	StatusPaymentVerified: {StatusQuoted},
	StatusFulfilled:       {StatusPaymentVerified, StatusInProgress},
	StatusFailed:          {StatusQuoted, StatusPending, StatusInProgress, StatusSubmitted, StatusPaymentVerified},
}

// ServiceTaskTransition carries the evidence a caller offers for a transition.
// PaidAmount and PaidRecipient are the payment proof checked against the
// server-side quote; they are required to enter payment_verified.
type ServiceTaskTransition struct {
	PaymentTxHash string
	PaidAmount    float64
	PaidRecipient string
	FailureReason string
	Source        string // "api", "websocket", ...; recorded in the audit event
}

// TransitionServiceTask moves a service request to status only when the move is
// a legal edge from the row's current status and, for payment_verified, the
// offered proof matches the stored quote. The status write is compare-and-set
// on the observed source status, so a concurrent writer cannot be overwritten.
// Every accepted and refused attempt on an existing id is audited.
func TransitionServiceTask(ctx context.Context, store *db.Store, id, status string, transitions ...ServiceTaskTransition) (map[string]string, error) {
	if store == nil {
		return nil, errors.New("service task database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	status = strings.TrimSpace(status)
	if id == "" {
		return nil, fmt.Errorf("%w: id is required", db.ErrNoRowsAffected)
	}
	if status == "" {
		return nil, errors.New("service task status is required")
	}
	var t ServiceTaskTransition
	if len(transitions) > 0 {
		t = transitions[0]
	}
	t.PaymentTxHash = strings.TrimSpace(t.PaymentTxHash)
	t.PaidRecipient = strings.TrimSpace(t.PaidRecipient)
	t.FailureReason = strings.TrimSpace(t.FailureReason)
	t.Source = strings.TrimSpace(t.Source)
	if t.Source == "" {
		t.Source = unspecifiedSource
	}

	var observed db.ServiceTransitionState
	var refusal string
	txErr := store.InTx(ctx, func(tx *sql.Tx) error {
		repo := db.NewServiceRequestsRepository(tx)
		state, err := repo.TransitionState(ctx, id)
		if err != nil {
			return err
		}
		observed = state
		if refusal = checkServiceTransition(state, status, t); refusal == "" {
			refusal, err = checkTxHashReuse(ctx, repo, id, status, t.PaymentTxHash)
			if err != nil {
				return err
			}
		}
		if refusal != "" {
			return ErrTransitionRefused
		}
		if err := repo.CompareAndSetStatus(ctx, id, state.Status, status, db.ServiceTransitionEvidence{
			PaymentTxHash: t.PaymentTxHash,
			PaidAmount:    t.PaidAmount,
			FailureReason: t.FailureReason,
		}); err != nil {
			return err
		}
		return db.NewServiceRequestEventsRepository(tx).Append(ctx, serviceEvent(id, state, status, db.ServiceEventAccepted, "", t))
	})
	if txErr != nil {
		return nil, refuseServiceTransition(ctx, store, id, status, observed, refusal, t, txErr)
	}

	result := map[string]string{"id": id, "status": status}
	if t.PaymentTxHash != "" {
		result["payment_tx_hash"] = t.PaymentTxHash
	}
	if t.FailureReason != "" {
		result["failure_reason"] = t.FailureReason
	}
	return result, nil
}

// checkServiceTransition returns why the move from state to target is refused,
// or "" when it is allowed. It is pure so the rules read in one place.
func checkServiceTransition(state db.ServiceTransitionState, target string, t ServiceTaskTransition) string {
	sources, known := allowedServiceTransitions[target]
	if !known {
		return fmt.Sprintf("unknown target status %q", target)
	}
	legal := false
	for _, s := range sources {
		if s == state.Status {
			legal = true
			break
		}
	}
	if !legal {
		return fmt.Sprintf("illegal transition %q -> %q", state.Status, target)
	}
	switch target {
	case StatusPaymentVerified:
		return checkPaymentProof(state, t)
	case StatusFulfilled:
		if !state.PaymentVerified {
			return "cannot fulfill: payment was never verified"
		}
	case StatusFailed:
		if t.FailureReason == "" {
			return "failure reason is required"
		}
	}
	return ""
}

// checkPaymentProof ports the Rust verify_service_payment checks. It proves the
// claim matches the quote; it does NOT prove the transfer happened on chain.
func checkPaymentProof(state db.ServiceTransitionState, t ServiceTaskTransition) string {
	switch {
	case t.PaymentTxHash == "":
		return "payment tx hash is required"
	case len(t.PaymentTxHash) > maxTxHashLen:
		return "payment tx hash is too long"
	case math.IsNaN(t.PaidAmount) || math.IsInf(t.PaidAmount, 0) || t.PaidAmount <= 0:
		return "paid amount must be a positive finite number"
	case state.QuoteExpired:
		return "quote has expired"
	case !strings.EqualFold(t.PaidRecipient, state.Recipient):
		return "payment recipient does not match the quote"
	case math.Abs(state.QuotedAmount-t.PaidAmount) > paymentAmountTolerance:
		return "paid amount does not match the quote"
	}
	return ""
}

// checkTxHashReuse refuses a payment proof whose tx hash already paid another request.
func checkTxHashReuse(ctx context.Context, repo *db.ServiceRequestsRepository, id, target, txHash string) (string, error) {
	if target != StatusPaymentVerified {
		return "", nil
	}
	used, err := repo.TxHashUsedElsewhere(ctx, txHash, id)
	if err != nil || !used {
		return "", err
	}
	return "payment tx hash already used by another request", nil
}

// refuseServiceTransition records the refused attempt outside the rolled-back
// transaction and returns the error the caller sees. A missing id has nothing
// to audit against, but the attempt is still recorded so probing is visible.
func refuseServiceTransition(ctx context.Context, store *db.Store, id, target string, observed db.ServiceTransitionState, refusal string, t ServiceTaskTransition, txErr error) error {
	reason := refusal
	if reason == "" {
		reason = txErr.Error()
	}
	auditErr := db.NewServiceRequestEventsRepository(store).Append(ctx, serviceEvent(id, observed, target, db.ServiceEventRefused, reason, t))
	if auditErr != nil {
		auditErr = fmt.Errorf("record refused service transition: %w", auditErr)
	}
	if refusal != "" {
		return errors.Join(fmt.Errorf("%w: %s", ErrTransitionRefused, refusal), auditErr)
	}
	return errors.Join(txErr, auditErr)
}

// serviceEvent builds the audit row: the offered evidence and the state it was
// judged against, as exact values, so a refusal can be explained later.
func serviceEvent(id string, state db.ServiceTransitionState, target, outcome, reason string, t ServiceTaskTransition) db.ServiceRequestEvent {
	evidence, _ := json.Marshal(map[string]any{
		"offered": map[string]any{
			"payment_tx_hash": t.PaymentTxHash,
			"paid_amount":     t.PaidAmount,
			"paid_recipient":  t.PaidRecipient,
			"failure_reason":  t.FailureReason,
		},
		"observed": map[string]any{
			"quoted_amount":    state.QuotedAmount,
			"recipient":        state.Recipient,
			"payment_tx_hash":  state.PaymentTxHash,
			"quote_expired":    state.QuoteExpired,
			"payment_verified": state.PaymentVerified,
		},
	})
	return db.ServiceRequestEvent{
		RequestID:    id,
		FromStatus:   state.Status,
		ToStatus:     target,
		Outcome:      outcome,
		Reason:       reason,
		Source:       t.Source,
		EvidenceJSON: string(evidence),
	}
}
