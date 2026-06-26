// Code organization: test file split from pipeline_run_verifier_test.go by
// responsibility (~500-line cap) — fail-closed guard-exhaustion behavior.
package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/testutil"
)

func TestPipeline_Run_HardGuardExhaustionDoesNotReturnFalseCapabilityDenial(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &falseCapabilityDenialExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation.",
		AgentID: "test-agent",
	})
	// DE-FANGED (capability-denial termination pilot): the capability-denial guard
	// no longer represses, so this turn does NOT exhaust into a canned blocker.
	// Instead the pipeline surfaces the real observed result (the directory listing
	// the executor actually produced). The incoherent "tools are now disabled" denial
	// must still NOT leak to the user, and we must not ship the generic canned line.
	if err != nil {
		t.Fatalf("de-fanged turn should finalize cleanly, got error: %v", err)
	}
	if strings.Contains(outcome.Content, "tools are now disabled") || strings.Contains(outcome.Content, "I can't directly read") {
		t.Fatalf("false capability denial leaked to the user: %q", outcome.Content)
	}
	if !strings.Contains(outcome.Content, "ARCHITECTURE.md") {
		t.Fatalf("expected the honest observed directory listing to be surfaced, got: %q", outcome.Content)
	}
	if strings.Contains(strings.ToLower(outcome.Content), "held this back") {
		t.Fatalf("de-fanged turn must not exhaust into the canned contract-blocker, got: %q", outcome.Content)
	}
	if strings.Contains(strings.ToLower(outcome.Content), "confident enough to send") {
		t.Fatalf("shipped the generic canned line instead of the honest answer: %q", outcome.Content)
	}
	if exec.calls < 1 {
		t.Fatalf("executor calls = %d, want at least 1 attempt", exec.calls)
	}
}

func TestPipeline_Run_PostDeferralFalseCapabilityDenialFailsClosed(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &deferralThenFalseCapabilityDenialExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   DefaultGuardChain(),
	})

	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code.",
		AgentID: "test-agent",
	})
	// Fails closed by withholding the false capability denial and shipping an honest
	// contract blocker, not by surfacing a terminal error / generic canned line (Defect D).
	if err != nil {
		t.Fatalf("fail-closed exhaustion should ship an honest blocker, got error: %v", err)
	}
	if strings.Contains(outcome.Content, "my tools are currently disabled") {
		t.Fatalf("false capability denial leaked to the user: %q", outcome.Content)
	}
	if !strings.Contains(strings.ToLower(outcome.Content), "held this back") {
		t.Fatalf("expected the honest contract-blocked message, got: %q", outcome.Content)
	}
	if exec.calls < 2 {
		t.Fatalf("executor calls = %d, want at least 2 bounded attempts", exec.calls)
	}
}
