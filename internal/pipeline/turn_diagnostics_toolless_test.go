package pipeline

import "testing"

// F-A3 (no-silent-failures): a turn that was OFFERED tools (request_tools>0),
// executed NONE (tool_call_count==0), produced NO ANSWER, and stalled (a
// stage_liveness_warning fired) is a silent failure — surface it as degraded even
// though stage_liveness_warning is otherwise excluded from degradation.
//
// The answer-produced guard is the RCA CC-1 fix: a legitimate no-tool direct answer —
// including a slow local model that trips the liveness timer while answering from
// recall — finalizes a non-empty response and must stay ok. Gating on the liveness
// coincidence ALONE (the original) stamped those correct turns degraded on prod.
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
		{
			// RCA CC-1 / F-A3 false positive, confirmed live on Duncan: a slow local
			// model answered directly from recall (no tool needed), tripped the liveness
			// timer, yet finalized a clean non-empty answer (inference path -> selected_len).
			// That is NOT a stall and must stay ok, or the quality tracker is poisoned.
			name:    "offered tools, none run, stalled, but finalized a non-empty answer -> ok",
			summary: TurnDiagnosticSummary{RequestTools: 3, ToolCallCount: 0},
			events: append(append([]TurnDiagnosticEvent{}, stall...),
				TurnDiagnosticEvent{Type: "response_finalized", Status: diagStatusOK, Details: map[string]any{"selected_len": 412}}),
			expected: diagStatusOK,
		},
		{
			name:    "streaming finalize path (content_len) also proves an answer -> ok",
			summary: TurnDiagnosticSummary{RequestTools: 3, ToolCallCount: 0},
			events: append(append([]TurnDiagnosticEvent{}, stall...),
				TurnDiagnosticEvent{Type: "response_finalized", Status: diagStatusOK, Details: map[string]any{"content_len": 88}}),
			expected: diagStatusOK,
		},
		{
			// The true silent failure survives the guard: offered tools, ran none,
			// stalled, and finalized an EMPTY answer (len 0) -> still degraded.
			name:    "offered tools, none run, stalled, finalized empty answer -> degraded",
			summary: TurnDiagnosticSummary{RequestTools: 8, ToolCallCount: 0},
			events: append(append([]TurnDiagnosticEvent{}, stall...),
				TurnDiagnosticEvent{Type: "response_finalized", Status: diagStatusOK, Details: map[string]any{"selected_len": 0}}),
			expected: diagStatusDegraded,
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
