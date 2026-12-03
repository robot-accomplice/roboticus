package retrypolicy

import (
	"kopos/internal/pipeline/guards"
	"strings"
	"testing"
)

// The scheduler-evidence projection must AUGMENT a substantive model answer with
// the observed cron inventory, never REPLACE it. A correct comparison verdict
// that merely omits the literal job names (contentMentionsSchedulerEvidence is a
// brittle name-substring match) must survive — discarding it is the answer-fidelity
// defect: the framework overwriting the model's correct cognition.
func TestProjectSchedulerInventory_AugmentsSubstantiveAnswer(t *testing.T) {
	ctx := &guards.GuardContext{
		UserPrompt: "do these cron jobs do different things, or are they redundant duplicates?",
		ToolResults: []guards.ToolResultEntry{{
			ToolName: "cron",
			Output: `[{"name":"Morning Digest","schedule":"0 6 * * *","task":"send digest"},` +
				`{"name":"Quiet Ticker","schedule":"0 6 * * *","task":"record tick"}]`,
		}},
	}
	// A correct verdict that does NOT name the jobs, so the brittle name match misses.
	modelAnswer := "Your two scheduled jobs run completely different task payloads, so they are not redundant. Keep both."

	projected, ok := ProjectSchedulerInventoryResultFromEvidence(modelAnswer, ctx)
	if !ok {
		t.Fatal("expected scheduler projection to fire (answer omits literal job names)")
	}
	if !strings.Contains(projected, "not redundant") {
		t.Fatalf("AUGMENT violated: the model's correct verdict was discarded: %q", projected)
	}
	if !strings.Contains(projected, "Morning Digest") {
		t.Fatalf("expected observed inventory appended as evidence: %q", projected)
	}
}

// A non-answer (investigate-later meta-prose) is REPLACED with the observed
// inventory — there is no correct cognition to preserve.
func TestProjectSchedulerInventory_ReplacesNonAnswer(t *testing.T) {
	ctx := &guards.GuardContext{
		UserPrompt: "do these cron jobs do different things, or are they redundant?",
		ToolResults: []guards.ToolResultEntry{{
			ToolName: "cron",
			Output:   `[{"name":"Morning Digest","schedule":"0 6 * * *","task":"send digest"}]`,
		}},
	}
	projected, ok := ProjectSchedulerInventoryResultFromEvidence("Let me check the cron jobs and compare them.", ctx)
	if !ok {
		t.Fatal("expected projection to fire for a meta-prose non-answer")
	}
	if strings.Contains(strings.ToLower(projected), "let me check") {
		t.Fatalf("non-answer meta-prose should be replaced, not preserved: %q", projected)
	}
	if !strings.Contains(projected, "Morning Digest") {
		t.Fatalf("expected observed inventory: %q", projected)
	}
}
