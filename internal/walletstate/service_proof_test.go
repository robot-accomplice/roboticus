package walletstate

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// Each case is a payment claim that matches the quote except in one respect. Any one
// mismatch means the agent was not paid what it asked, so the claim must be refused,
// the row must stay quoted, and the refusal must be audited.
func TestTransitionServiceTask_RefusesProofThatDoesNotMatchTheQuote(t *testing.T) {
	cases := map[string]ServiceTaskTransition{
		"underpaid":         {PaymentTxHash: "0x1", PaidAmount: 9.99, PaidRecipient: "0xrecipient"},
		"paid to elsewhere": {PaymentTxHash: "0x1", PaidAmount: 10, PaidRecipient: "0xattacker"},
		"no amount":         {PaymentTxHash: "0x1", PaidRecipient: "0xrecipient"},
		"negative amount":   {PaymentTxHash: "0x1", PaidAmount: -10, PaidRecipient: "0xrecipient"},
	}
	for name, proof := range cases {
		t.Run(name, func(t *testing.T) {
			store := walletTestStore(t)
			seedServiceRequestWithStatus(t, store, "req", StatusQuoted)
			_, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "req", StatusPaymentVerified, proof)
			if !errors.Is(err, ErrTransitionRefused) {
				t.Fatalf("err = %v, want ErrTransitionRefused", err)
			}
			if got := serviceStatus(t, store, "req"); got != StatusQuoted {
				t.Fatalf("status = %q, want quoted", got)
			}
			if got := eventOutcomes(t, store, "req"); !slices.Equal(got, []string{"refused"}) {
				t.Fatalf("events = %v, want [refused]", got)
			}
		})
	}
}

// A quote is an offer with a deadline. Payment proof that arrives after it must not
// lock the agent into a price it no longer offers.
func TestTransitionServiceTask_RefusesExpiredQuote(t *testing.T) {
	store := walletTestStore(t)
	seedServiceRequestWithStatus(t, store, "req", StatusQuoted)
	if _, err := store.ExecContext(context.Background(),
		`UPDATE service_requests SET quote_expires_at = datetime('now','-1 minute') WHERE id = 'req'`); err != nil {
		t.Fatalf("expire quote: %v", err)
	}
	_, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "req", StatusPaymentVerified, validProof("0x1"))
	if !errors.Is(err, ErrTransitionRefused) {
		t.Fatalf("err = %v, want ErrTransitionRefused", err)
	}
}

// One on-chain payment must pay for one request. Reusing its tx hash for a second request
// would get two deliveries for one payment.
func TestTransitionServiceTask_RefusesReusedTxHash(t *testing.T) {
	store := walletTestStore(t)
	seedServiceRequestWithStatus(t, store, "first", StatusQuoted)
	seedServiceRequestWithStatus(t, store, "second", StatusQuoted)
	if _, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "first", StatusPaymentVerified, validProof("0xAbC")); err != nil {
		t.Fatalf("first payment: %v", err)
	}
	// Hex case is not significant, so a re-cased hash is the same payment.
	_, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "second", StatusPaymentVerified, validProof("0xabc"))
	if !errors.Is(err, ErrTransitionRefused) {
		t.Fatalf("err = %v, want ErrTransitionRefused", err)
	}
	if got := serviceStatus(t, store, "second"); got != StatusQuoted {
		t.Fatalf("status = %q, want quoted", got)
	}
}

// Probing for request ids must leave a trail even though there is no row to change.
func TestTransitionServiceTask_UnknownIDIsAudited(t *testing.T) {
	store := walletTestStore(t)
	_, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "ghost", StatusPaymentVerified, validProof("0x1"))
	if err == nil {
		t.Fatal("transition of an unknown id must fail")
	}
	if got := eventOutcomes(t, store, "ghost"); !slices.Equal(got, []string{"refused"}) {
		t.Fatalf("events = %v, want [refused]", got)
	}
}

// The swap and tax-payout routes send targets ("started", "reconciled", "confirmed")
// that are not service request states. Until those flows get their own state machine,
// the guard must refuse them rather than write an arbitrary status.
func TestTransitionServiceTask_RefusesUnknownTarget(t *testing.T) {
	store := walletTestStore(t)
	seedServiceRequestWithStatus(t, store, "req", StatusPending)
	_, err := TransitionServiceTask(context.Background(), store, chainConfirms{}, "req", "confirmed")
	if !errors.Is(err, ErrTransitionRefused) {
		t.Fatalf("err = %v, want ErrTransitionRefused", err)
	}
	if got := serviceStatus(t, store, "req"); got != StatusPending {
		t.Fatalf("status = %q, want pending", got)
	}
}
