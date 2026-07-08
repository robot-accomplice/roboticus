package pipeline

import "testing"

// F-A3 (no-silent-failures): a turn that was OFFERED tools (request_tools>0) but
// executed NONE (tool_call_count==0) AND stalled (a stage_liveness_warning fired) is a
// silent failure — the model was asked to act, hung, produced no tool action, yet the
// turn is currently reported "ok" because stage_liveness_warning is excluded from
// degradation. Surface it as degraded. Guarded on the liveness signal so a legitimate
// no-tool conversational answer (tools offered but not needed, no stall) stays ok.
// Recorded-state RCA: 46 local turns marked ok with 0 tools despite ~8 offered.
func TestFinalTurnStatus_ToollessStallIsDegraded(t *testing.T) {
	stall := []TurnDiagnosticEvent{{Type: "stage_liveness_warning", Status: diagStatusError}}

	cases := []struct {
		name     string
		summary  TurnDiagnosticSummary
		events   []TurnDiagnosticEvent
		expected string
	}{
		{
			name:     "offered tools, none run, stalled -> degraded",
			summary:  TurnDiagnosticSummary{RequestTools: 8, ToolCallCount: 0},
			events:   stall,
			expected: diagStatusDegraded,
		},
		{
			name:     "offered tools, none run, NO stall (legit conversational) -> ok",
			summary:  TurnDiagnosticSummary{RequestTools: 8, ToolCallCount: 0},
			events:   nil,
			expected: diagStatusOK,
		},
		{
			name:     "no tools offered, stalled -> ok (pure conversational, not a tool failure)",
			summary:  TurnDiagnosticSummary{RequestTools: 0, ToolCallCount: 0},
			events:   stall,
			expected: diagStatusOK,
		},
		{
			name:     "tools offered AND executed, stalled -> ok (the tool ran)",
			summary:  TurnDiagnosticSummary{RequestTools: 8, ToolCallCount: 2},
			events:   stall,
			expected: diagStatusOK,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := finalTurnStatus(tc.summary, tc.events); got != tc.expected {
				t.Errorf("finalTurnStatus = %q, want %q", got, tc.expected)
			}
		})
	}
}
