package llm

import (
	"roboticus/internal/ledgervocab"
	"strings"
	"testing"
)

// TestFrameworkFaultReason_SeparatesTheFrameworkFromTheModel is the predicate the whole
// benchmark-fault blocker turns on: a row's tool calls did not all succeed, so is the score a
// measurement of the MODEL or of the system around it?
//
// Getting this wrong in either direction breaks the benchmark. Excusing the model's own bad tool
// calls stops it measuring the thing it exists to measure; blaming the model for the framework's
// refusals is how a Qwen2.5-Coder-7B CODING baseline fell 0.76 -> 0.21 on 2026-08-04 and replaced
// the last good figure.
//
// It reads db's recorded status vocabulary and never the output text. That is deliberate: this
// distinction was previously recoverable only by substring-matching prose, which reworded itself
// into silence.
func TestFrameworkFaultReason_SeparatesTheFrameworkFromTheModel(t *testing.T) {
	t.Run("framework refusals are named", func(t *testing.T) {
		got := FrameworkFaultReason([]ToolFault{
			{ToolName: "write_file", Status: ledgervocab.ToolCallStatusDeniedSandbox,
				Output: "absolute paths must be in allowed_paths list"},
		})
		if got == "" {
			t.Fatal("a sandbox refusal produced no reason; the row would read as the model's failure")
		}
		if !strings.Contains(got, "write_file") || !strings.Contains(got, ledgervocab.ToolCallStatusDeniedSandbox) {
			t.Errorf("reason %q must name the tool and the recorded status so the row is actionable", got)
		}
	})

	t.Run("the model's own mistakes are NOT excused", func(t *testing.T) {
		for _, status := range []string{ledgervocab.ToolCallStatusInvalidArguments, ledgervocab.ToolCallStatusUnknownTool} {
			if got := FrameworkFaultReason([]ToolFault{{ToolName: "write_file", Status: status}}); got != "" {
				t.Errorf("status %q was attributed to the framework (%q); calling a tool badly is "+
					"the model's doing and is exactly the quality signal being measured", status, got)
			}
		}
	})

	t.Run("a tool failing on its own terms is not a refusal", func(t *testing.T) {
		if got := FrameworkFaultReason([]ToolFault{
			{ToolName: "http_fetch", Status: ledgervocab.ToolCallStatusError, Output: "connection refused"},
		}); got != "" {
			t.Errorf("a generic tool error was attributed to the framework: %q", got)
		}
	})

	t.Run("no faults, no reason", func(t *testing.T) {
		if got := FrameworkFaultReason(nil); got != "" {
			t.Errorf("a clean row produced %q", got)
		}
	})

	t.Run("stable across orderings", func(t *testing.T) {
		a := []ToolFault{
			{ToolName: "write_file", Status: ledgervocab.ToolCallStatusDeniedSandbox},
			{ToolName: "bash", Status: ledgervocab.ToolCallStatusDenied},
		}
		b := []ToolFault{a[1], a[0]}
		if FrameworkFaultReason(a) != FrameworkFaultReason(b) {
			t.Errorf("the same row read two ways:\n  %q\n  %q",
				FrameworkFaultReason(a), FrameworkFaultReason(b))
		}
	})
}
