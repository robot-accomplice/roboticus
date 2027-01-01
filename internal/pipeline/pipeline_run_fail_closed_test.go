// Code organization: test file split from pipeline_run_verifier_test.go by
// responsibility (~500-line cap) — fail-closed guard-exhaustion behavior.
package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/pipeline/guards"
	"roboticus/internal/testutil"
)

// (removed) TestPipeline_Run_HardGuardExhaustionDoesNotReturnFalseCapabilityDenial was deleted with the guards and verifier in ad43dc6e:
// it pinned the guard that caught a false capability denial in the delivered answer.

func TestPipeline_Run_PostDeferralFalseCapabilityDenialFailsClosed(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &deferralThenFalseCapabilityDenialExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   guards.DefaultGuardChain(),
	})

	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code.",
		AgentID: "test-agent",
	})
	// F25 + capability-denial de-fang: the turn is NO LONGER withheld behind a canned
	// "we held this back ... try again/rephrase" non-answer. It finalizes cleanly and
	// delivers the model's content instead of a canned substitution (operator: no
	// canned messages; preserve the model's cognition). The correctness of a
	// capability denial is now a generation-time SHAPING concern, not a reactive
	// withhold.
	if err != nil {
		t.Fatalf("de-fanged turn should finalize cleanly, got error: %v", err)
	}
	if strings.Contains(strings.ToLower(outcome.Content), "held this back") {
		t.Fatalf("F25: must not substitute a canned 'held this back' non-answer, got: %q", outcome.Content)
	}
	if strings.TrimSpace(outcome.Content) == "" {
		t.Fatalf("expected the model's content to be delivered, got empty")
	}
}
