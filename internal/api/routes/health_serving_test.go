package routes

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func cfgWith(primary string, fallbacks ...string) *core.Config {
	c := core.DefaultConfig()
	c.Models.Primary = primary
	c.Models.Fallback = fallbacks
	return &c
}

// THE defect, reproduced: a live probe found /api/health reporting {"status":"ok"} throughout a 100%
// outage of the chat path, while its own providers array showed the responsible provider degraded.
// The field was the string literal "ok" and had never reflected anything.
func TestHealth_ReportsDegradedWhenNoConfiguredRouteCanServe(t *testing.T) {
	got := assessServing([]llm.ProviderStatus{
		{Name: "deepseek", State: llm.CircuitOpen, HealthState: "unavailable"},
		// Plenty of other providers sit at a closed breaker simply because nothing ever tried them.
		{Name: "openai", State: llm.CircuitClosed, HealthState: "unknown"},
		{Name: "groq", State: llm.CircuitClosed, HealthState: "unknown"},
	}, cfgWith("deepseek/deepseek-v4-flash"), nil)

	if got.CanServeCompletions {
		t.Error("the only configured route is open/unavailable; the daemon cannot serve")
	}
	if got.Status != healthDegraded {
		t.Errorf("status = %q, want %q", got.Status, healthDegraded)
	}
	if got.Reason == "" {
		t.Error("a degraded report must name WHICH route is unusable, or it is a colour rather than a diagnosis")
	}
}

// The opposite failure, and just as useless: a signal that is always red gets muted, and then it is
// not a signal either. A default install lists ~23 providers, nearly all unconfigured and untried.
// Their state must not drag the verdict down.
func TestHealth_UnconfiguredProvidersDoNotDragTheVerdictDown(t *testing.T) {
	got := assessServing([]llm.ProviderStatus{
		{Name: "deepseek", State: llm.CircuitClosed, HealthState: "unknown"}, // the configured one, fine
		{Name: "openai", State: llm.CircuitOpen, HealthState: "unavailable"}, // never configured
		{Name: "venice", State: llm.CircuitOpen, HealthState: "unavailable"},
		{Name: "xai", State: llm.CircuitOpen, HealthState: "unavailable"},
	}, cfgWith("deepseek/deepseek-v4-flash"), nil)

	if !got.CanServeCompletions {
		t.Errorf("providers the operator never configured must not make the daemon look down: %+v", got)
	}
}

// One usable fallback is enough: the product still works, so the signal must stay green.
func TestHealth_AUsableFallbackKeepsItServing(t *testing.T) {
	got := assessServing([]llm.ProviderStatus{
		{Name: "deepseek", State: llm.CircuitOpen, HealthState: "unavailable"},
		{Name: "anthropic", State: llm.CircuitClosed, HealthState: "unknown"},
	}, cfgWith("deepseek/deepseek-v4-flash", "anthropic/claude-sonnet-4"), nil)

	if !got.CanServeCompletions {
		t.Error("a healthy configured fallback means the daemon can still serve")
	}
}

// A recovering provider must not flap the signal. Half-open is the state a breaker sits in WHILE
// being probed; reporting that as down would page an operator for exactly the transient blips they
// do not want to be woken for.
func TestHealth_RecoveringProviderIsNotReportedDown(t *testing.T) {
	got := assessServing([]llm.ProviderStatus{
		{Name: "deepseek", State: llm.CircuitHalfOpen, HealthState: "degraded"},
	}, cfgWith("deepseek/deepseek-v4-flash"), nil)

	if !got.CanServeCompletions {
		t.Error("a half-open (recovering, being probed) breaker must not read as an outage")
	}
}

// Credit exhaustion is an outage for the operator even though the provider is reachable: requests
// will not succeed until it is topped up, and the reason must say so rather than blaming the network.
func TestHealth_CreditExhaustionIsAnOutageWithATruthfulReason(t *testing.T) {
	got := assessServing([]llm.ProviderStatus{
		{Name: "deepseek", State: llm.CircuitClosed, HealthState: "unknown", CreditTripped: true},
	}, cfgWith("deepseek/deepseek-v4-flash"), nil)

	if got.CanServeCompletions {
		t.Error("a credit-exhausted sole route cannot serve")
	}
	if got.Reason == "" || !contains(got.Reason, "credit") {
		t.Errorf("the reason must name credit exhaustion, not a generic failure: %q", got.Reason)
	}
	// ...but a credit probe in flight is a recovery attempt, not a settled outage.
	probing := assessServing([]llm.ProviderStatus{
		{Name: "deepseek", State: llm.CircuitClosed, CreditTripped: true, CreditProbing: true},
	}, cfgWith("deepseek/deepseek-v4-flash"), nil)
	if !probing.CanServeCompletions {
		t.Error("a credit top-up probe in flight must not be reported as a settled outage")
	}
}

// An unknown state must not masquerade as a diagnosis in either direction. With nothing to assess
// against, inventing "degraded" would be as dishonest as the constant "ok" this replaces.
func TestHealth_NoAssessableRouteDoesNotInventAVerdict(t *testing.T) {
	for _, tc := range []struct {
		name string
		st   []llm.ProviderStatus
		cfg  *core.Config
	}{
		{"no providers", nil, cfgWith("deepseek/x")},
		{"no config", []llm.ProviderStatus{{Name: "deepseek"}}, nil},
		{"route names an unknown provider", []llm.ProviderStatus{{Name: "openai"}}, cfgWith("deepseek/x")},
		{"bare model name, no provider", []llm.ProviderStatus{{Name: "openai"}}, cfgWith("some-model")},
	} {
		if got := assessServing(tc.st, tc.cfg, nil); !got.CanServeCompletions || got.Status != healthOK {
			t.Errorf("%s: must not invent a degraded verdict, got %+v", tc.name, got)
		}
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

// Isolates the open-breaker branch. The degraded test above sets BOTH an open breaker and an
// "unavailable" health state, so it stays green even if the breaker check is deleted -- the other
// branch catches it. A breaker can be open while health_state is merely "degraded" or "unknown"
// (the breaker tripped on consecutive failures before any health probe concluded), and that route
// still cannot be dispatched to.
func TestHealth_OpenBreakerAloneIsEnoughToBeUnusable(t *testing.T) {
	got := assessServing([]llm.ProviderStatus{
		{Name: "deepseek", State: llm.CircuitOpen, HealthState: "degraded"},
	}, cfgWith("deepseek/deepseek-v4-flash"), nil)

	if got.CanServeCompletions {
		t.Error("an open breaker alone means the route cannot be dispatched to, regardless of health_state")
	}
	if !contains(got.Reason, "breaker") {
		t.Errorf("the reason must name the breaker: %q", got.Reason)
	}
}
