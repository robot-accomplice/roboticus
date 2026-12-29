package ledgervocab

import "testing"

// TestToolCallStatusIsFrameworkFault_ExcludesModelChurnSuppressions verifies GitHub #404:
// actual framework refusals (sandbox, policy, out-of-surface, readonly blocks) are framework
// faults, whereas anti-churn and duplicate-replay suppressions (suppressed, suppressed_replay)
// reflect model repetition and must not pause or invalidate a benchmark run.
func TestToolCallStatusIsFrameworkFault_ExcludesModelChurnSuppressions(t *testing.T) {
	faults := []string{
		ToolCallStatusDenied,
		ToolCallStatusDeniedSandbox,
		ToolCallStatusBlocked,
		ToolCallStatusBlockedReadonly,
		ToolCallStatusBlockedSourceReadRequired,
		ToolCallStatusBlockedDuplicateSourceRead,
		ToolCallStatusOutOfSurface,
		ToolCallStatusBlockedSubagentToolScope,
	}
	for _, s := range faults {
		if !ToolCallStatusIsFrameworkFault(s) {
			t.Errorf("ToolCallStatusIsFrameworkFault(%q) = false, want true", s)
		}
	}

	nonFaults := []string{
		ToolCallStatusSuccess,
		ToolCallStatusSuppressed,
		ToolCallStatusSuppressedReplay,
		ToolCallStatusInvalidArguments,
		ToolCallStatusUnknownTool,
		ToolCallStatusError,
	}
	for _, s := range nonFaults {
		if ToolCallStatusIsFrameworkFault(s) {
			t.Errorf("ToolCallStatusIsFrameworkFault(%q) = true, want false", s)
		}
	}
}
