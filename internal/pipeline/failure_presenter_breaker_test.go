package pipeline

import (
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/turndiag"
)

// TestPresentUserVisibleFailure_NamesBreakerOpenDistinctly pins breaker sub-defect
// (4): when the turn's only route was blocked by an OPEN circuit breaker (a
// provider_circuit_open skip with no model attempt running), the user-facing
// message must name the breaker and its self-recovery distinctly — NOT the
// generic "providers unreachable (network or credit limits)" line, which on a
// cloud-disabled local-only box misattributes a self-recovering local breaker to
// an outage it isn't.
func TestPresentUserVisibleFailure_NamesBreakerOpenDistinctly(t *testing.T) {
	events := []turndiag.TurnDiagnosticEvent{{
		Type:    "fallback_triggered",
		Details: map[string]any{"reason_code": "provider_circuit_open", "provider": "bundled-llama.cpp"},
	}}
	msg := PresentUserVisibleFailure(FailurePresentationInput{
		Err:     core.NewError(core.ErrLLM, "provider bundled-llama.cpp circuit breaker open"),
		Summary: &turndiag.TurnDiagnosticSummary{InferenceAttempts: 0},
		Events:  events,
	})
	if !strings.Contains(strings.ToLower(msg), "circuit breaker") || !strings.Contains(msg, "bundled-llama.cpp") {
		t.Fatalf("breaker-open failure must be named distinctly with the provider, got: %q", msg)
	}
	if strings.Contains(strings.ToLower(msg), "network or credit limits") {
		t.Fatalf("must not misattribute a breaker block to the generic providers-unreachable line, got: %q", msg)
	}
}

// TestPresentUserVisibleFailure_BreakerCaseRequiresNoAttempt pins the guard on the
// breaker-specific case: if a model actually ran this turn (InferenceAttempts > 0),
// the failure is not a pure breaker block, so the breaker-specific message must
// NOT be used — fall through to the generic provider-degradation explanation.
func TestPresentUserVisibleFailure_BreakerCaseRequiresNoAttempt(t *testing.T) {
	events := []turndiag.TurnDiagnosticEvent{{
		Type:    "fallback_triggered",
		Details: map[string]any{"reason_code": "provider_circuit_open", "provider": "bundled-llama.cpp"},
	}}
	msg := PresentUserVisibleFailure(FailurePresentationInput{
		Err:     core.NewError(core.ErrLLM, "inference failed"),
		Summary: &turndiag.TurnDiagnosticSummary{InferenceAttempts: 2},
		Events:  events,
	})
	if strings.Contains(strings.ToLower(msg), "circuit breaker") {
		t.Fatalf("with a real attempt this turn, the breaker-specific message must not be used, got: %q", msg)
	}
}

// TestPresentUserVisibleFailure_TimeoutDegradationIsNotMisattributed pins the
// answer-fidelity fix: a turn that degraded purely on inference TIMEOUTS (a slow
// local model exceeding its deadline) must NOT be reported as "providers
// unreachable (network or credit limits)" with "try again in a moment" — the
// recorded prod failure was a deterministic 32h local-deadline defect that "try
// again" never resolved. Name the model speed/timeout limit instead.
func TestPresentUserVisibleFailure_TimeoutDegradationIsNotMisattributed(t *testing.T) {
	events := []turndiag.TurnDiagnosticEvent{{
		Type:    "fallback_triggered",
		Details: map[string]any{"reason_code": "provider_timeout", "provider": "bundled-llama.cpp"},
	}}
	msg := PresentUserVisibleFailure(FailurePresentationInput{
		Err:     core.NewError(core.ErrLLM, "all providers failed"),
		Summary: &turndiag.TurnDiagnosticSummary{InferenceAttempts: 1},
		Events:  events,
	})
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "network or credit") || strings.Contains(lower, "out of credits") {
		t.Fatalf("timeout degradation must not be misattributed to network/credit, got: %q", msg)
	}
	if !strings.Contains(lower, "time") {
		t.Fatalf("timeout degradation should name the model speed/timeout limit, got: %q", msg)
	}
}
