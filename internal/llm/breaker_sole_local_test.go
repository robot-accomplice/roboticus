package llm

import (
	"context"
	"testing"
)

// A circuit breaker exists to fail OVER to an alternative provider. A sole local
// route (the only candidate, and it is local) has no alternative, so once its
// breaker is open — from whatever non-exempt errors accumulated (local load/deadline
// timeouts are already exempted in recordFailedAttempt) — it must not BLOCK the only
// model. Blocking converts a transient/slow local into a total outage: the
// net-harmful over-sensitive-breaker-on-a-local-model the operator flagged ("that
// circuit breaker is way too sensitive, particularly for a local model"). These
// tests pin that intent, and pin that the two EXPLICIT trips (payment exhaustion and
// the operator force-open kill-switch) still block even a sole local route.

// tripOrdinary opens the breaker via the ordinary failure threshold.
func tripOrdinary(cb *CircuitBreaker) {
	cfg := DefaultCircuitBreakerConfig()
	for i := 0; i < cfg.Threshold; i++ {
		cb.RecordFailure()
	}
}

func TestBreakerSkipError_SoleLocalBypassesOrdinaryOpen(t *testing.T) {
	pm := providerModel{provider: "bundled-llama.cpp", model: "Qwen2.5-3B-Instruct-Q4_K_M.gguf"}

	// Sole local route: an ordinary open breaker must be BYPASSED (permit the call).
	cb := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	tripOrdinary(cb)
	if cb.Allow() {
		t.Fatal("precondition: breaker should be open after threshold failures")
	}
	if err := breakerSkipError(context.Background(), cb, pm, true); err != nil {
		t.Fatalf("sole local route: an ordinary open breaker must not block the only model, got skip error: %v", err)
	}

	// Not a sole local route (e.g. a fallback exists, or the provider is cloud): the
	// breaker still skips the candidate — existing failover behavior is preserved.
	cb2 := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	tripOrdinary(cb2)
	if err := breakerSkipError(context.Background(), cb2, pm, false); err == nil {
		t.Fatal("non-sole route: an ordinary open breaker must still skip the candidate (fail over)")
	}
}

func TestBreakerSkipError_SoleLocalStillBlocksCreditTrip(t *testing.T) {
	pm := providerModel{provider: "bundled-llama.cpp", model: "Qwen2.5-3B-Instruct-Q4_K_M.gguf"}
	cb := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	cb.RecordCreditError() // explicit 402 payment failure

	if err := breakerSkipError(context.Background(), cb, pm, true); err == nil {
		t.Fatal("credit-exhaustion is an explicit funding state and must still block, even a sole local route")
	}
}

func TestBreakerSkipError_SoleLocalStillBlocksForceOpen(t *testing.T) {
	pm := providerModel{provider: "bundled-llama.cpp", model: "Qwen2.5-3B-Instruct-Q4_K_M.gguf"}
	cb := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	cb.ForceOpen() // operator kill-switch

	if err := breakerSkipError(context.Background(), cb, pm, true); err == nil {
		t.Fatal("operator force-open is an explicit kill-switch and must still block, even a sole local route")
	}
}
