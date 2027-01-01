package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/core"
	"roboticus/internal/pipeline/guards"
)

// ceilingExecutor mimics the ReAct loop stopping at its turn ceiling: it returns the content the
// loop finalized ALONGSIDE ErrMaxTurns, which is exactly the pairing the retry runner used to drop.
type ceilingExecutor struct {
	content string
	calls   int
}

func (e *ceilingExecutor) RunLoop(_ context.Context, _ *Session) (string, int, error) {
	e.calls++
	return e.content, 7, core.NewError(agent.ErrMaxTurns, "exceeded max turns (5)")
}

// The work salvaged at the turn ceiling must SURVIVE. The retry runner returned the bare error and
// never assigned run.Content, so a run that stopped one turn short of finishing threw away
// everything it had done and surfaced as a generic failure.
func TestGuardRetry_TurnCeilingPreservesFinalizedWork(t *testing.T) {
	exec := &ceilingExecutor{content: "Found the listing and filled 8 of 9 fields."}
	run, err := retryWithGuardsDetailed(context.Background(), exec, NewSession("s", "a", "n"),
		guards.NewGuardChain(), RetryPolicy{MaxRetries: 2}, nil, nil, nil)

	if err != nil {
		t.Fatalf("a turn-ceiling stop with salvaged content is not a turn failure: %v", err)
	}
	if run.Content != exec.content {
		t.Errorf("finalized work must survive: got %q, want %q", run.Content, exec.content)
	}
	if !run.TurnCeilingHit {
		t.Error("the run must be MARKED as ceiling-truncated; without it a partial answer is indistinguishable from a completed one")
	}
	if run.Turns != 7 {
		t.Errorf("turns spent must still be counted, got %d", run.Turns)
	}
	// Retrying runs straight back into the same ceiling and burns another full budget.
	if exec.calls != 1 {
		t.Errorf("a ceiling stop must not be retried, got %d calls", exec.calls)
	}
}

// A ceiling stop that salvaged NOTHING has no answer to deliver, so it must still surface as an
// error rather than a silent empty success.
func TestGuardRetry_TurnCeilingWithNoContentStillErrors(t *testing.T) {
	exec := &ceilingExecutor{content: "   "}
	run, err := retryWithGuardsDetailed(context.Background(), exec, NewSession("s", "a", "n"),
		guards.NewGuardChain(), RetryPolicy{MaxRetries: 2}, nil, nil, nil)
	if err == nil {
		t.Fatal("an empty ceiling stop has nothing to deliver and must not report success")
	}
	if run.TurnCeilingHit {
		t.Error("nothing was salvaged, so there is no partial answer to mark")
	}
}

// A turn-budget stop is a FRAMEWORK exhaustion, not a provider failure. Wrapping it in ErrLLM told
// operators and RCA that inference broke when the run had simply run out of allotted turns.
func TestTurnBudgetExhausted_IsNotAnLLMError(t *testing.T) {
	if core.ErrTurnBudgetExhausted == nil {
		t.Fatal("turn-budget exhaustion needs its own error class")
	}
	if strings.Contains(core.ErrTurnBudgetExhausted.Error(), "llm") {
		t.Errorf("must not read as an llm failure: %q", core.ErrTurnBudgetExhausted.Error())
	}
}
