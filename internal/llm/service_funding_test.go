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

// TestResetBreaker_ClearsDurableFundingTrip pins the operator-reset contract: a
// manual reset is the "I've topped this up" signal, so it must clear the durable
// credit-trip SYNCHRONOUSLY — otherwise the provider re-trips on the next restart
// (field bug: `circuit reset` looked successful but moonshot came back OPEN after
// a restart because the durable record was never cleared).
func TestResetBreaker_ClearsDurableFundingTrip(t *testing.T) {
	s := fundingTestService(t, "moonshot")
	ctx := context.Background()
	s.saveFundingState(ctx, map[string]time.Time{"moonshot": time.Now().Add(-time.Hour)})

	if err := s.ResetBreaker("moonshot"); err != nil {
		t.Fatalf("ResetBreaker: %v", err)
	}
	if _, present := s.loadFundingState(ctx)["moonshot"]; present {
		t.Fatal("operator ResetBreaker must clear the durable credit-trip (no bgWorker in test — must be synchronous)")
	}
}

// TestResetAllBreakers_ClearsAllDurableFundingTrips pins the same for the
// reset-all path: an operator all-clear drops every durable credit-trip.
func TestResetAllBreakers_ClearsAllDurableFundingTrips(t *testing.T) {
	s := fundingTestService(t, "moonshot")
	s.providers["deepseek"] = &Client{}
	ctx := context.Background()
	s.saveFundingState(ctx, map[string]time.Time{"moonshot": time.Now(), "deepseek": time.Now()})

	s.ResetAllBreakers()
	if got := len(s.loadFundingState(ctx)); got != 0 {
		t.Fatalf("operator ResetAllBreakers must clear ALL durable credit-trips; %d remain", got)
	}
}

// TestFundingObserver_RestoreIsSilent pins the no-boot-spam guarantee: restoring
// persisted funding state at startup must NOT fire the funding observer. The
// user was already told when the provider first tripped; re-announcing every
// known-unfunded provider on each restart would be noise. Recovery/trip
// notifications fire only on genuine runtime transitions (the persist/clear
// chokepoints), not on restore.
func TestFundingObserver_RestoreIsSilent(t *testing.T) {
	s := fundingTestService(t, "moonshot")
	s.saveFundingState(context.Background(), map[string]time.Time{"moonshot": time.Now()})

	fired := false
	s.SetFundingObserver(func(string, bool) { fired = true })
	s.restoreFundingState()

	if fired {
		t.Fatal("restoreFundingState must not fire the funding observer (no boot spam)")
	}
}

// TestFundingObserver_FiresThroughChokepoint pins that the observer is invoked
// with the provider and the correct paused flag.
func TestFundingObserver_FiresThroughChokepoint(t *testing.T) {
	s := fundingTestService(t, "moonshot")
	var gotProvider string
	var gotPaused bool
	called := 0
	s.SetFundingObserver(func(p string, paused bool) {
		gotProvider, gotPaused = p, paused
		called++
	})

	s.fireFundingObserver("moonshot", true)
	if called != 1 || gotProvider != "moonshot" || gotPaused != true {
		t.Fatalf("paused fire: called=%d provider=%q paused=%v", called, gotProvider, gotPaused)
	}
	s.fireFundingObserver("moonshot", false)
	if called != 2 || gotPaused != false {
		t.Fatalf("restored fire: called=%d paused=%v", called, gotPaused)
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
