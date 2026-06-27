package llm

import "testing"

// TestCircuitBreaker_RecoverFromHealthClosesTrippedBreaker pins the stuck-breaker
// recovery: a verified provider-health signal closes a tripped breaker
// immediately, instead of leaving the sole local route blocked until the cooldown
// elapses. RCA: the bundled-chat breaker tripped during the 14B's ~75s cold load
// and never self-recovered while /health was 200 the whole time.
func TestCircuitBreaker_RecoverFromHealthClosesTrippedBreaker(t *testing.T) {
	cb := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	for i := 0; i < DefaultCircuitBreakerConfig().Threshold; i++ {
		cb.RecordFailure()
	}
	if cb.Allow() {
		t.Fatal("precondition: breaker should be open after threshold failures")
	}
	if !cb.RecoverFromHealth() {
		t.Fatal("RecoverFromHealth should report it cleared a tripped breaker")
	}
	if !cb.Allow() {
		t.Fatal("a verified health signal must close the breaker so the healthy route is usable at once")
	}
}

// TestCircuitBreaker_RecoverFromHealthRespectsOperatorAndCredit pins the boundary:
// a health probe answers "is the process serving", not "did the operator mean to
// disable this" or "is the account funded". It must NOT override a force-open
// kill-switch or a real credit trip — those clear only via an explicit Reset.
func TestCircuitBreaker_RecoverFromHealthRespectsOperatorAndCredit(t *testing.T) {
	forced := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	forced.ForceOpen()
	if forced.RecoverFromHealth() {
		t.Fatal("RecoverFromHealth must report no-op against an operator force-open")
	}
	if forced.Allow() {
		t.Fatal("a health signal must NOT clear the operator force-open kill-switch")
	}

	credit := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	credit.RecordCreditError()
	if credit.RecoverFromHealth() {
		t.Fatal("RecoverFromHealth must report no-op against a real credit trip")
	}
	if credit.Allow() {
		t.Fatal("a health signal must NOT clear a real credit (402) trip")
	}
}
