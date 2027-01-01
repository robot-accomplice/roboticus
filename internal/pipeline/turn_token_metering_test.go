package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/llm"
	"roboticus/internal/pipeline/guards"
	"roboticus/internal/testutil"
)

// meteredExecutor reports two model attempts through the inference observer, the
// same way the llm layer does on a real multi-step turn.
type meteredExecutor struct{ attempts [][2]int }

func (e *meteredExecutor) RunLoop(ctx context.Context, session *Session) (string, int, error) {
	obs := llm.InferenceObserverFromContext(ctx)
	for _, a := range e.attempts {
		if obs != nil {
			obs.RecordEvent("model_attempt_started", "ok", "", "", map[string]any{"model_call_purpose": "initial_answer"})
			obs.RecordEvent("model_attempt_finished", "ok", "", "", map[string]any{"tokens_in": a[0], "tokens_out": a[1]})
		}
	}
	session.AddAssistantMessage("Here is the draft.", nil)
	return "Here is the draft.", len(e.attempts), nil
}

// KOP-401: a 308 s turn on loyd logged tokens_out=0 and wrote tokens_in=0,
// tokens_out=0 to the turns row, while turn_diagnostics held 61,417 prompt and
// 530 decode tokens. A latency or cost RCA that reads the turns row or the
// "pipeline completed" log line sees a turn that cost nothing. The turn totals
// must be the sum over every model attempt in the turn.
func TestRun_TurnTokensAreTheSumOfEveryModelAttempt(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &meteredExecutor{attempts: [][2]int{{5600, 120}, {5900, 410}}}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Guards: guards.DefaultGuardChain()})

	cfg := PresetAPI()
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.TaskOperatingState = "test"
	cfg.GuardSet = guards.GuardSetNone

	outcome, err := pipe.Run(context.Background(), cfg, Input{Content: "show me the draft", AgentID: "test-agent"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	const wantIn, wantOut = 5600 + 5900, 120 + 410
	if outcome.TokensIn != wantIn || outcome.TokensOut != wantOut {
		t.Fatalf("outcome tokens = %d/%d, want %d/%d", outcome.TokensIn, outcome.TokensOut, wantIn, wantOut)
	}
	var rowIn, rowOut int
	if err := store.QueryRowContext(context.Background(),
		`SELECT tokens_in, tokens_out FROM turns WHERE id = ?`, outcome.TurnID,
	).Scan(&rowIn, &rowOut); err != nil {
		t.Fatalf("read turns row: %v", err)
	}
	if rowIn != wantIn || rowOut != wantOut {
		t.Fatalf("turns row tokens = %d/%d, want %d/%d", rowIn, rowOut, wantIn, wantOut)
	}
}
