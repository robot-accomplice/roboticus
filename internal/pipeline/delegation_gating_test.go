package pipeline

import (
	"context"
	"testing"
)

// TestStageDelegation_DisabledSkipsDispatch pins that agent.delegation_enabled=false
// (surfaced as DelegationDisabled) actually STOPS dispatch, not just hides the
// advertised capability. With delegation disabled, a delegated decomposition with
// subtasks must skip cleanly — if the gate did not short-circuit, executeDelegation
// would run against the unconfigured deps and fail, so a clean (nil,nil) here is a
// real assertion that the flag gates dispatch.
func TestStageDelegation_DisabledSkipsDispatch(t *testing.T) {
	pipe := New(PipelineDeps{DelegationDisabled: true})
	pc := &pipelineContext{
		cfg:    Config{DelegatedExecution: true},
		decomp: &DecompositionResult{Decision: DecompDelegated, Subtasks: []string{"do the thing"}},
	}

	out, err := pipe.stageDelegation(context.Background(), pc)
	if err != nil {
		t.Fatalf("disabled delegation should skip cleanly, got err: %v", err)
	}
	if out != nil {
		t.Fatalf("agent.delegation_enabled=false must NOT dispatch delegated work, got outcome: %+v", out)
	}
}
