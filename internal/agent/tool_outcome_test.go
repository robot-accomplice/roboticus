package agent

import (
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

// The recorded trail must not call a failure a success.
//
// This is the defect that made the whole fabrication class possible. A real capture:
//
//	browser_set_file_input | status=success | "Browser action failed: cdp: Node is not a file input element"
//
// The browser layer knew (ActionResult.Success=false) and the tools boundary turned that into prose,
// so the dispatcher -- which derived status purely from the Go error -- recorded success. Every
// consumer downstream then had to infer failure by string-matching that prose, the truthfulness
// guards could only ask whether a tool RAN rather than whether it SUCCEEDED, and a model asserting
// "Submit Success: Yes" contradicted no fact the framework held.
func TestToolExecutionStatus_ReportsFailureNotSuccess(t *testing.T) {
	tests := []struct {
		name   string
		result *agenttools.Result
		want   string
	}{
		{
			name: "the real capture: a failed browser actuation",
			result: &agenttools.Result{
				Output:  "Browser action failed: cdp: Node is not a file input element",
				Outcome: agenttools.OutcomeFailed,
			},
			want: "failed",
		},
		{
			name:   "partial work claims neither success nor failure",
			result: &agenttools.Result{Output: "Attached 2 of 3 files.", Outcome: agenttools.OutcomePartial},
			want:   "partial",
		},
		{
			// A delivered-but-unconfirmed actuation (a submit that may have landed) must record
			// "unconfirmed", never "success": recording it as success would affirmatively claim it
			// worked, contradicting the ledger's ActuationUnverified and the Output's caveat.
			name:   "unconfirmed actuation is not success",
			result: &agenttools.Result{Output: "the click was dispatched but its result was not confirmed", Outcome: agenttools.OutcomeUnconfirmed},
			want:   "unconfirmed",
		},
		{
			name:   "explicit success",
			result: &agenttools.Result{Output: "Clicked ref e9.", Outcome: agenttools.OutcomeSuccess},
			want:   "success",
		},
		{
			// Fail-closed migration: a tool that never sets Outcome behaves EXACTLY as it does
			// today. Silence must never be read as a claim -- but it must also not regress the
			// tools that have not migrated yet.
			name:   "unmigrated tool (Outcome unset) is unchanged from today",
			result: &agenttools.Result{Output: "Some legacy output."},
			want:   "success",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := toolExecutionStatus(tt.result); got != tt.want {
				t.Errorf("status = %q, want %q\nOutput was: %q", got, tt.want, tt.result.Output)
			}
		})
	}
}

// The zero value must be Unknown, not Success: a tool that stays silent must not be able to claim
// it succeeded. This is what makes the per-tool migration fail-closed rather than fail-open.
func TestToolOutcome_ZeroValueIsUnknown(t *testing.T) {
	var o agenttools.Outcome
	if o != agenttools.OutcomeUnknown {
		t.Fatalf("zero value = %v, want OutcomeUnknown: silence would otherwise read as a success claim", o)
	}
	if o.String() != "unknown" {
		t.Errorf("zero value renders %q, want %q", o.String(), "unknown")
	}
}
