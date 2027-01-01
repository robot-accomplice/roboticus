package routes

import (
	"errors"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// RECORDED (release soak 2026-08-19, baseline-primary stage). A daemon whose database held ZERO
// tables -- main file a bare "SQLite format 3", WAL containing no CREATE TABLE -- served
// /api/health 200 with can_serve_completions=true and answered POST /api/sessions with 201, then
// returned HTTP 500 for 31 consecutive turns. Serving health was derived from PROVIDER statuses
// alone and never once asked whether the store could take a write, so every liveness signal the
// daemon offered was green while it could not record a single turn. Three hours of soak ran
// against it.
//
// This is the same defect the surface was BUILT to fix, one layer down: /api/health once answered
// "ok" while its own providers array showed the responsible provider degraded. Providers were then
// consulted; persistence still was not.

// Healthy providers must NOT rescue a daemon that cannot persist. If this ever passes with
// CanServeCompletions true, the blind spot is back.
func TestAssessServing_UnusableStoreDegradesDespiteHealthyProviders(t *testing.T) {
	cfg := &core.Config{}
	cfg.Models.Primary = "openai/gpt-4o"
	statuses := []llm.ProviderStatus{{Name: "openai", State: llm.CircuitClosed}}

	if healthy := assessServing(statuses, cfg, nil); !healthy.CanServeCompletions {
		t.Fatalf("control failed: a healthy provider + healthy store must serve, got %+v", healthy)
	}

	got := assessServing(statuses, cfg, errors.New("database schema is not readable"))

	if got.CanServeCompletions {
		t.Fatal("a daemon that cannot record a turn reported itself able to serve completions; " +
			"this is the exact signal that let 31 turns fail against a 'healthy' daemon")
	}
	if got.Status != healthDegraded {
		t.Errorf("status = %q, want %q", got.Status, healthDegraded)
	}
	// The reason must NAME persistence. A degraded report whose cause is unstated sends the reader
	// to the providers, which are fine, and the real fault stays hidden.
	if !strings.Contains(strings.ToLower(got.Reason), "persistence") {
		t.Errorf("reason %q does not name persistence as the fault", got.Reason)
	}
	if !strings.Contains(got.Reason, "schema is not readable") {
		t.Errorf("reason %q drops the underlying store error", got.Reason)
	}
}

// Persistence must DOMINATE, not be averaged with the provider verdict: a store that cannot take a
// write makes the turn impossible no matter how sick or healthy the providers are.
func TestAssessServing_StoreFailureDominatesProviderVerdict(t *testing.T) {
	cfg := &core.Config{}
	cfg.Models.Primary = "openai/gpt-4o"
	storeErr := errors.New("no store")

	for _, tc := range []struct {
		name string
		st   []llm.ProviderStatus
	}{
		{"no providers at all", nil},
		{"provider circuit open", []llm.ProviderStatus{{Name: "openai", State: llm.CircuitOpen}}},
		{"provider perfectly healthy", []llm.ProviderStatus{{Name: "openai", State: llm.CircuitClosed}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := assessServing(tc.st, cfg, storeErr); got.CanServeCompletions {
				t.Fatalf("store failure was overridden by the provider verdict: %+v", got)
			}
		})
	}
	// Including the branch that previously short-circuited to ok before any assessment ran.
	if got := assessServing(nil, nil, storeErr); got.CanServeCompletions {
		t.Fatalf("the nil-config early return skipped the store check: %+v", got)
	}
}
