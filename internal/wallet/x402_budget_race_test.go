package wallet

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// accumulatingLedger is the ledger the budget gate actually faces: SumSince reflects what has been
// recorded so far. fakeLedger returns a FIXED sum, which cannot express the race at all -- with a
// constant total, concurrent readers seeing the same value is correct rather than a defect.
//
// It is internally locked on purpose. The race under test must be in the HANDLER's
// check -> authorize -> record sequence, not manufactured by an unsafe test double; a data race in
// the ledger would make the test fail for a reason that says nothing about the product.
type accumulatingLedger struct {
	mu    sync.Mutex
	cents int64
}

func (l *accumulatingLedger) RecordPayment(_ context.Context, amountCents int64, _ string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cents += amountCents
	return nil
}

func (l *accumulatingLedger) SumSince(_ context.Context, _ time.Time) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cents, nil
}

func (l *accumulatingLedger) total() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cents
}

// THE RACE (KOP-102 (#336)). HandlePayment read the ledger totals, checked them against the hourly and daily
// caps, signed the authorization, and only THEN recorded the payment, with nothing spanning the
// three. Concurrent authorizations all read the same pre-update totals, all passed the gates, and
// together spent past the cap.
//
// It is money, and it is silent: the ledger cannot catch it afterwards, because by the time the
// second record lands the authorization is already signed. Run with -race, this also proves the
// sequence is free of data races, but the assertion that matters is the TOTAL: a cap that can be
// exceeded by going fast is not a cap.
func TestHandlePayment_ConcurrentAuthorizationsCannotExceedTheHourlyCap(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	const (
		payers      = 8
		limitDollar = 4.0
	)
	policy := NewTreasuryPolicy(TreasuryConfig{PerPaymentCap: 100, HourlyTransferLimit: limitDollar})
	ledger := &accumulatingLedger{}
	h := NewX402HandlerGated(w, policy, ledger, nil)
	body, _ := json.Marshal(PaymentRequirements{Amount: 1.00, Recipient: "0xabc", ChainID: 8453})

	var (
		start     sync.WaitGroup
		done      sync.WaitGroup
		mu        sync.Mutex
		succeeded int
	)
	start.Add(1)
	for i := 0; i < payers; i++ {
		done.Add(1)
		go func() {
			defer done.Done()
			start.Wait() // release them together, so the reads genuinely overlap
			if _, err := h.HandlePayment(context.Background(), body); err == nil {
				mu.Lock()
				succeeded++
				mu.Unlock()
			}
		}()
	}
	start.Done()
	done.Wait()

	// Four $1.00 payments fill a $4.00 hourly budget exactly; the fifth must be refused.
	if succeeded != int(limitDollar) {
		t.Errorf("%d payments were authorized against a $%.2f hourly cap, want %d: concurrent authorizations read the same pre-update total and all passed the gate",
			succeeded, limitDollar, int(limitDollar))
	}
	if got := ledger.total(); got > int64(limitDollar*100) {
		t.Errorf("ledger total is %d cents, over the %d-cent cap: money was authorized that the budget gate was supposed to refuse",
			got, int64(limitDollar*100))
	}
}

// The lock must not change single-payment behaviour, and must not deadlock on the rejection path --
// an early return that skipped the release would wedge every later payment for that wallet, turning
// a budget breach into a total payment outage.
func TestHandlePayment_RejectedPaymentReleasesTheWalletLock(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	policy := NewTreasuryPolicy(TreasuryConfig{PerPaymentCap: 0.10, HourlyTransferLimit: 100})
	ledger := &accumulatingLedger{}
	h := NewX402HandlerGated(w, policy, ledger, nil)

	tooBig, _ := json.Marshal(PaymentRequirements{Amount: 5.00, Recipient: "0xabc", ChainID: 8453})
	if _, err := h.HandlePayment(context.Background(), tooBig); err == nil {
		t.Fatal("a payment over the per-payment cap must be refused")
	}

	okSize, _ := json.Marshal(PaymentRequirements{Amount: 0.05, Recipient: "0xabc", ChainID: 8453})
	done := make(chan error, 1)
	go func() { _, e := h.HandlePayment(context.Background(), okSize); done <- e }()
	select {
	case e := <-done:
		if e != nil {
			t.Fatalf("the next payment should succeed: %v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the wallet lock was not released by the rejection path: every later payment is wedged")
	}
}

// Different wallets must not serialize against each other. A single global mutex would make one
// slow balance RPC stall every other wallet's payments, which is a throughput bug introduced by a
// correctness fix.
func TestWalletSpendLock_IsPerWalletNotGlobal(t *testing.T) {
	releaseA := lockWalletSpend("0xAAA")
	defer releaseA()

	done := make(chan struct{})
	go func() {
		releaseB := lockWalletSpend("0xBBB")
		releaseB()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a second wallet blocked on the first wallet's lock: the lock is global, not per-wallet")
	}
}
