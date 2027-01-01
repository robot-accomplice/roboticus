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

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/wallet"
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

	// Set by TransitionServiceTask, never by a caller: what the chain said about the payment.
	onChain       *wallet.VerifiedTransfer
	chainRefusal  string
	verifiedQuote db.ServiceTransitionState
}

// PaymentVerifier proves a service payment on chain. The caller's own claim of amount and
// recipient is never proof: before C4 (assessment 2026-12-15) any caller that sent a hash and the
// quoted numbers moved a request to payment_verified with no transfer at all.
type PaymentVerifier interface {
	VerifyUSDCTransfer(ctx context.Context, txHash, recipient string, baseUnits int64) (wallet.VerifiedTransfer, error)
}

// PaymentVerifierFromConfig builds the on-chain verifier from the wallet settings. A nil result
// with an error means payments cannot be verified; TransitionServiceTask then refuses them.
func PaymentVerifierFromConfig(cfg *core.Config) (PaymentVerifier, error) {
	if cfg == nil {
		return nil, errors.New("no configuration")
	}
	confirmations := cfg.Wallet.PaymentConfirmations
	if confirmations < 0 {
		confirmations = 0
	}
	v, err := wallet.NewTransferVerifier(cfg.Wallet.RPCURL, cfg.Wallet.USDCAddress, uint64(confirmations))
	if err != nil {
		return nil, err // a nil interface, not a typed nil pointer the guard would call
	}
	return v, nil
}

// PaymentVerifierFor returns the verifier a transition to target needs: nil for every target but
// payment_verified, and nil there too when the wallet settings cannot verify (the guard refuses).
func PaymentVerifierFor(cfg *core.Config, target string) PaymentVerifier {
	if target != StatusPaymentVerified {
		return nil
	}
	v, _ := PaymentVerifierFromConfig(cfg)
	return v
}

// TransitionServiceTask moves a service request to status only when the move is
// a legal edge from the row's current status and, for payment_verified, the
// offered proof matches the stored quote. The status write is compare-and-set
// on the observed source status, so a concurrent writer cannot be overwritten.
// Every accepted and refused attempt on an existing id is audited.
func TransitionServiceTask(ctx context.Context, store *db.Store, verifier PaymentVerifier, id, status string, transitions ...ServiceTaskTransition) (map[string]string, error) {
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

	if status == StatusPaymentVerified {
		verifyPaymentOnChain(ctx, store, verifier, id, &t)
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
	if refusal := checkServiceEdge(state, target); refusal != "" {
		return refusal
	}
	switch target {
	case StatusPaymentVerified:
		if refusal := checkPaymentProof(state, t); refusal != "" {
			return refusal
		}
		return checkOnChainProof(state, t)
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

// checkServiceEdge refuses a target that is unknown or not reachable from the current status.
func checkServiceEdge(state db.ServiceTransitionState, target string) string {
	sources, known := allowedServiceTransitions[target]
	if !known {
		return fmt.Sprintf("unknown target status %q", target)
	}
	for _, s := range sources {
		if s == state.Status {
			return ""
		}
	}
	return fmt.Sprintf("illegal transition %q -> %q", state.Status, target)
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

// verifyPaymentOnChain asks the chain whether the offered tx paid the stored quote. It runs before
// the database transaction, so a slow RPC never holds the single SQLite writer; the transaction
// then refuses the move if the quote changed in between. The result goes into t for the guard
// and the audit row.
func verifyPaymentOnChain(ctx context.Context, store *db.Store, verifier PaymentVerifier, id string, t *ServiceTaskTransition) {
	state, err := db.NewServiceRequestsRepository(store).TransitionState(ctx, id)
	if err != nil || checkServiceEdge(state, StatusPaymentVerified) != "" || checkPaymentProof(state, *t) != "" {
		return // the guard inside the transaction refuses it and records why
	}
	t.verifiedQuote = state
	if verifier == nil {
		t.chainRefusal = "on-chain payment verification is not configured (wallet.rpc_url and wallet.usdc_address)"
		return
	}
	baseUnits, err := wallet.USDCBaseUnits(state.QuotedAmount)
	if err != nil {
		t.chainRefusal = err.Error()
		return
	}
	proof, err := verifier.VerifyUSDCTransfer(ctx, t.PaymentTxHash, state.Recipient, baseUnits)
	if err != nil {
		t.chainRefusal = err.Error()
		return
	}
	t.onChain = &proof
}

// checkOnChainProof refuses payment_verified unless the chain confirmed this tx paid the quote
// the guard now sees.
func checkOnChainProof(state db.ServiceTransitionState, t ServiceTaskTransition) string {
	switch {
	case t.chainRefusal != "":
		return t.chainRefusal
	case t.onChain == nil:
		return "payment was not verified on chain"
	case t.onChain.TxHash != "" && !strings.EqualFold(t.onChain.TxHash, t.PaymentTxHash):
		return "verified transaction does not match the offered tx hash"
	case t.verifiedQuote.QuotedAmount != state.QuotedAmount || !strings.EqualFold(t.verifiedQuote.Recipient, state.Recipient):
		return "quote changed during payment verification"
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
		"on_chain":         t.onChain,
		"on_chain_refusal": t.chainRefusal,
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
