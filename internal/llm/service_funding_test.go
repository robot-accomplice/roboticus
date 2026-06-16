package llm

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/db"
)

// fundingTestService builds a minimal Service backed by a real temp store with a
// single configured provider, enough to exercise the synchronous funding-state
// persistence path without the full inference stack.
func fundingTestService(t *testing.T, provider string) *Service {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "funding.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &Service{
		store:     store,
		breakers:  NewBreakerRegistry(DefaultCircuitBreakerConfig()),
		providers: map[string]*Client{provider: {}},
	}
}

// TestFundingState_PersistsAndRestoresAcrossRestart pins the durability contract:
// a credit-exhausted provider written to durable state is re-marked credit-
// tripped on the next startup (restoreFundingState), so routing keeps avoiding it
// across a restart instead of re-paying the discovery call. The original trip
// time is preserved so the recovery-probe interval continues rather than resets.
func TestFundingState_PersistsAndRestoresAcrossRestart(t *testing.T) {
	s := fundingTestService(t, "moonshot")
	ctx := context.Background()

	tripped := time.Now().Add(-30 * time.Minute).Round(time.Second)
	s.saveFundingState(ctx, map[string]time.Time{"moonshot": tripped})

	// Fresh registry simulates a process restart (in-memory breaker state lost).
	s.breakers = NewBreakerRegistry(DefaultCircuitBreakerConfig())
	if s.breakers.Get("moonshot").IsCreditTripped() {
		t.Fatal("precondition: a fresh breaker must not be credit-tripped")
	}

	s.restoreFundingState()

	if !s.breakers.Get("moonshot").IsCreditTripped() {
		t.Fatal("restoreFundingState must re-mark the persisted provider credit-tripped")
	}
	// The preserved trip time must keep the breaker blocked (interval not elapsed)
	// rather than immediately probing as if freshly tripped.
	if s.breakers.Get("moonshot").Allow() {
		t.Fatal("restored breaker should remain blocked until the original recheck interval elapses")
	}
}

// TestFundingState_RoundTripLoadSave pins the load/save serialization and that an
// absent key reads as empty (no provider ever exhausted), not an error.
func TestFundingState_RoundTripLoadSave(t *testing.T) {
	s := fundingTestService(t, "moonshot")
	ctx := context.Background()

	if got := s.loadFundingState(ctx); len(got) != 0 {
		t.Fatalf("absent funding key must load empty, got %v", got)
	}

	want := time.Now().Add(-time.Hour).Round(time.Second)
	s.saveFundingState(ctx, map[string]time.Time{"moonshot": want})

	got := s.loadFundingState(ctx)
	if !got["moonshot"].Equal(want) {
		t.Fatalf("round-trip mismatch: got %v want %v", got["moonshot"], want)
	}
}

// TestFundingState_RestoreSkipsUnconfiguredProvider pins that a persisted
// provider that is no longer configured is ignored on restore (it will be dropped
// on the next write) rather than creating a phantom breaker.
func TestFundingState_RestoreSkipsUnconfiguredProvider(t *testing.T) {
	s := fundingTestService(t, "moonshot")
	s.saveFundingState(context.Background(), map[string]time.Time{"a-removed-provider": time.Now()})

	s.restoreFundingState()

	if s.breakers.Get("a-removed-provider").IsCreditTripped() {
		t.Fatal("restore must not credit-trip a provider that is no longer configured")
	}
}
