package pipeline

import (
	"context"
	"errors"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/core"
	"roboticus/internal/pipeline/guards"
	"roboticus/internal/pipeline/turndiag"
)

type emptyLoopExecutor struct {
	calls int
}

func (e *emptyLoopExecutor) RunLoop(_ context.Context, _ *Session) (string, int, error) {
	e.calls++
	return "   \n\t ", 1, nil
}

// Regression for KOP-414: an empty model response must fail deterministically with
// agent.ErrEmptyResponse on the first pass (zero extra model round trips) and record
// primary_diagnosis = "empty_model_response" rather than misreporting as a turn ceiling.
func TestGuardRetry_EmptyResponseFailsDeterministicallyWithTrueCause(t *testing.T) {
	exec := &emptyLoopExecutor{}
	sess := NewSession("sess-empty-reply", "agent-1", "TestBot")

	run, err := retryWithGuardsDetailed(context.Background(), exec, sess,
		guards.FullGuardChain(), RetryPolicy{MaxRetries: 2}, nil, nil, nil)
	if !errors.Is(err, agent.ErrEmptyResponse) {
		t.Fatalf("expected agent.ErrEmptyResponse, got %v", err)
	}
	if !errors.Is(err, core.ErrLLM) {
		t.Fatalf("expected core.ErrLLM wrap, got %v", err)
	}
	if exec.calls != 1 {
		t.Fatalf("empty response must not add extra model round trips; got %d calls, want 1", exec.calls)
	}

	p := &Pipeline{}
	dr := turndiag.NewTurnDiagnosticsRecorder("turn-empty-1", sess.ID, "agent-1")
	_, _, _, _, wrappedErr, handled := p.handleInitialGuardError(context.Background(), sess, &run, err, dr)
	if !handled || !errors.Is(wrappedErr, agent.ErrEmptyResponse) {
		t.Fatalf("handleInitialGuardError handled=%v err=%v, want handled with ErrEmptyResponse", handled, wrappedErr)
	}
	if got := dr.SummarySnapshot().PrimaryDiagnosis; got != "empty_model_response" {
		t.Fatalf("primary_diagnosis = %q, want empty_model_response", got)
	}
}
