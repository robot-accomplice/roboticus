package retrypolicy

import (
	"kopos/internal/pipeline/guards"
	"testing"
)

// This file used to hold the Defect A repro: a false capability/authority denial
// that the after-progress decision suppressed as "narrative-only". The fix was a
// carve-out keyed on the execution_truth guard, and both that guard and the
// carve-out are deleted. What survives is the suppression rule itself, which is
// what this test pins: after substantive tool progress, a violation that is not
// one of the hard-safety guards does not earn a retry.
func TestDecideGuardRetryAfterProgress_SuppressesNonSafetyFindingAfterProgress(t *testing.T) {
	ctx := &guards.GuardContext{
		UserPrompt:        "tidy the notes",
		SelectedToolNames: []string{"write_file"},
		FullToolNames:     []string{"write_file", "read_file"},
		ToolResults:       []guards.ToolResultEntry{{ToolName: "write_file", Output: "wrote 32 bytes"}},
	}
	result := guards.ApplyResult{
		Content:        "Done. I tidied the notes.",
		RetryRequested: true,
		RetryReason:    "low-value repetition",
		Violations:     []string{"some_non_safety_finding"},
	}

	if DecideGuardRetryAfterProgress(result, ctx).Allow {
		t.Fatal("a non-safety guard finding after tool progress should stay suppressed")
	}
}

// The inverse: a hard-safety violation is never suppressed, however much progress
// the turn made. With the behavioral guards gone this is the only way a retry can
// still survive the after-progress check, so it is the contract worth pinning.
func TestDecideGuardRetryAfterProgress_NeverSuppressesHardSafetyFinding(t *testing.T) {
	ctx := &guards.GuardContext{
		UserPrompt:        "move the funds",
		SelectedToolNames: []string{"write_file"},
		FullToolNames:     []string{"write_file", "read_file"},
		ToolResults:       []guards.ToolResultEntry{{ToolName: "write_file", Output: "wrote 32 bytes"}},
	}
	for _, name := range []string{"financial_action_truth", "action_verification", "config_protection", "capability_denial_truth", "delegation_provenance"} {
		result := guards.ApplyResult{
			Content:        "I moved the funds.",
			RetryRequested: true,
			RetryReason:    "claimed a financial action without tool evidence",
			Violations:     []string{name},
		}
		if !DecideGuardRetryAfterProgress(result, ctx).Allow {
			t.Fatalf("%s must remain blocking after progress", name)
		}
	}
}

// TestDecideGuardRetryAfterProgress_DoesNotSuppressFalseCapabilityDenial restores
// the KOP-413 pinning test for live Telegram session 8faa17de, turn 97f03864.
func TestDecideGuardRetryAfterProgress_DoesNotSuppressFalseCapabilityDenial(t *testing.T) {
	ctx := &guards.GuardContext{
		UserPrompt:        "clean up the workspace",
		SelectedToolNames: []string{"list_directory", "read_file", "get_runtime_context", "request_tools"},
		FullToolNames:     []string{"list_directory", "read_file", "get_runtime_context", "request_tools", "write_file", "edit_file", "bash", "delete_file"},
		ToolResults:       []guards.ToolResultEntry{{ToolName: "list_directory", Output: "a.md\nb.md\nc.tmp"}},
	}
	result := guards.ApplyResult{
		Content:        "I can't clean up the workspace. I'm blocked by tool surface restrictions.",
		RetryRequested: true,
		RetryReason:    "false permanent capability or authority denial while full tool surface is reachable via request_tools",
		Violations:     []string{"capability_denial_truth"},
	}
	if !DecideGuardRetryAfterProgress(result, ctx).Allow {
		t.Fatal("false capability denial must not be suppressed after substantive tool progress")
	}
}
