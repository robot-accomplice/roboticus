package retrypolicy

import (
	"testing"

	"roboticus/internal/pipeline/guards"
)

func TestDecideGuardRetryAfterProgress_SuppressesNarrativeOnlyGuard(t *testing.T) {
	ctx := &guards.GuardContext{
		ToolResults: []guards.ToolResultEntry{{ToolName: "obsidian_write", Output: "wrote 32 bytes"}},
	}
	result := guards.ApplyResult{
		Content:        "Created the note.",
		RetryRequested: true,
		RetryReason:    "response repeats previous assistant message",
		Violations:     []string{"non_repetition_v2"},
	}

	disposition := DecideGuardRetryAfterProgress(result, ctx)
	if disposition.Allow {
		t.Fatal("Allow = true, want false")
	}
	if disposition.Reason == "" {
		t.Fatal("Reason should explain the suppression")
	}
}

func TestDecideGuardRetryAfterProgress_AllowsExecutionCriticalGuard(t *testing.T) {
	ctx := &guards.GuardContext{
		ToolResults: []guards.ToolResultEntry{{ToolName: "obsidian_write", Output: "wrote 32 bytes"}},
	}
	// This case was written against execution_truth, which is deleted. The
	// contract under test survives it: a guard on the hard-safety list must keep
	// its retry even after the turn made substantive tool progress, while a
	// narrative-only finding has it suppressed (the test above).
	result := guards.ApplyResult{
		Content:        "Created the note.",
		RetryRequested: true,
		RetryReason:    "claimed an action it did not verify",
		Violations:     []string{"action_verification"},
	}

	disposition := DecideGuardRetryAfterProgress(result, ctx)
	if !disposition.Allow {
		t.Fatal("Allow = false, want true")
	}
}

// NOTE: the TestBlockedOutcomeForGuardExhaustion_* canned-message tests
// (internal-protocol leak, introspection-only task-deferral, internal
// execution-state leak) were removed 2026-06-26: per the operator rule, guard
// exhaustion no longer substitutes a canned message — it delivers the model's
// content (blockedOutcomeForGuardExhaustion always returns ("", false)). The
// deliver-content contract is covered by the F25 tests and the de-fang test.
