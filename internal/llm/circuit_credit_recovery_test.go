package llm

import (
	"testing"
	"time"
)

// creditBreaker returns a breaker with a short recheck interval and an already-
// elapsed credit trip, so Allow() will issue a recovery probe on the next call.
func creditBreaker(t *testing.T, interval time.Duration) *CircuitBreaker {
	t.Helper()
	cfg := DefaultCircuitBreakerConfig()
	cfg.CreditRecheckInterval = interval
	cb := NewCircuitBreaker(cfg)
	cb.RecordCreditError()
	return cb
}

// TestCreditRecheck_ProbeRecoversOnTopUp pins the funding-recovery lifecycle: a
// credit-exhausted provider stays blocked until the recheck interval elapses,
// then ONE probe is permitted, and a successful probe (account topped up) clears
// the sticky credit trip and fully closes the breaker.
func TestCreditRecheck_ProbeRecoversOnTopUp(t *testing.T) {
	cb := creditBreaker(t, time.Hour)

	if cb.Allow() {
		t.Fatal("credit-tripped breaker must block before the recheck interval elapses")
	}

	// Simulate the interval having elapsed by back-dating the trip.
	cb.RestoreCreditTripped(time.Now().Add(-2 * time.Hour))

	if !cb.Allow() {
		t.Fatal("a recovery probe must be permitted once the recheck interval has elapsed")
	}
	if cb.Allow() {
		t.Fatal("only ONE probe may be in flight at a time")
	}

	cb.RecordSuccess() // top-up confirmed
	if cb.IsCreditTripped() {
		t.Fatal("a successful recovery probe must clear the credit trip")
	}
	if !cb.Allow() {
		t.Fatal("breaker must be closed after recovery")
	}
}

// TestCreditRecheck_ProbeReconfirmsExhaustion pins that a probe which credit-
// fails again keeps the provider blocked and re-arms the interval (no probe
// storm).
func TestCreditRecheck_ProbeReconfirmsExhaustion(t *testing.T) {
	cb := creditBreaker(t, time.Hour)
	cb.RestoreCreditTripped(time.Now().Add(-2 * time.Hour))

	if !cb.Allow() {
		t.Fatal("recovery probe should be permitted")
	}
	cb.RecordCreditError() // still unfunded

	if !cb.IsCreditTripped() {
		t.Fatal("a re-confirmed exhaustion must keep the credit trip")
	}
	if cb.Allow() {
		t.Fatal("interval must re-arm after a failed probe — no immediate second probe")
	}
}

// TestCreditRecheck_NonPaymentProbeFailureConsumesProbe pins that a probe which
// fails for a non-402 reason is consumed (credit trip persists, interval re-arms)
// rather than counting against the normal failure window.
func TestCreditRecheck_NonPaymentProbeFailureConsumesProbe(t *testing.T) {
	cb := creditBreaker(t, time.Hour)
	cb.RestoreCreditTripped(time.Now().Add(-2 * time.Hour))

	if !cb.Allow() {
		t.Fatal("recovery probe should be permitted")
	}
	cb.RecordFailure() // probe failed, but not for payment

	if !cb.IsCreditTripped() {
		t.Fatal("a non-payment probe failure must not clear the credit trip")
	}
	if cb.Allow() {
		t.Fatal("interval must re-arm after a consumed probe")
	}
}

// TestCreditRecheck_DisabledKeepsStickyForever pins that interval=0 preserves the
// prior sticky-forever behavior (manual reset only) — no auto-probe.
func TestCreditRecheck_DisabledKeepsStickyForever(t *testing.T) {
	cb := creditBreaker(t, 0)
	cb.RestoreCreditTripped(time.Now().Add(-100 * time.Hour))

	if cb.Allow() {
		t.Fatal("with recheck disabled, a credit-tripped breaker must never auto-probe")
	}
	cb.Reset()
	if !cb.Allow() {
		t.Fatal("manual reset must restore the breaker")
	}
}
