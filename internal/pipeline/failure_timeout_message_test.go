package pipeline

import (
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/turndiag"
)

// TestPresentUserVisibleFailure_TimeoutIsActionableNotDeadEnd pins the turn-timeout UX
// fix (operator: the canned "couldn't finish in time" giveup is unacceptable). A pure
// inference-timeout degradation must produce an HONEST, ACTIONABLE message — the real
// cause (local-model speed limit, not network/billing), the concrete elapsed time, and a
// next step (faster model / GPU offload) — never the old dead-end giveup. (The bundled
// sidecar isn't running in the test, so this exercises the genuine-timeout branch, not
// the cold-start branch.)
func TestPresentUserVisibleFailure_TimeoutIsActionableNotDeadEnd(t *testing.T) {
	input := FailurePresentationInput{
		Err:     core.ErrLLM,
		Summary: &turndiag.TurnDiagnosticSummary{TotalMs: 240000},
		Events: []turndiag.TurnDiagnosticEvent{
			{Type: "fallback_triggered", Details: map[string]any{"reason_code": "provider_timeout"}},
		},
	}
	msg := PresentUserVisibleFailure(input)
	low := strings.ToLower(msg)

	if strings.Contains(low, "couldn't finish this in time") {
		t.Errorf("old dead-end giveup still present: %q", msg)
	}
	if !strings.Contains(low, "not a network or billing") {
		t.Errorf("timeout must not be misattributed to network/billing: %q", msg)
	}
	for _, want := range []string{"speed", "faster", "240s"} {
		if !strings.Contains(low, want) {
			t.Errorf("timeout message missing %q (must be actionable + concrete): %q", want, msg)
		}
	}
}
