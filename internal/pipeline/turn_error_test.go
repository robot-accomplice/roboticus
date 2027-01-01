package pipeline

import (
	"context"
	"errors"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/guards"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/testutil"
)

// failingExecutor fails INSIDE the ReAct loop, which is where the failures that matter happen: after
// a session and turn exist, and after the loop may already have run tools.
type failingExecutor struct{ err error }

func (f *failingExecutor) RunLoop(_ context.Context, _ *Session) (string, int, error) {
	return "", 0, f.err
}

func failingPipeline(t *testing.T, execErr error) *Pipeline {
	t.Helper()
	store := testutil.TempStore(t)
	mockServer := testutil.MockLLMServer(t, func(map[string]any) (int, any) {
		return 200, map[string]any{
			"id": "test", "model": "mock",
			"choices": []map[string]any{
				{"message": map[string]string{"role": "assistant", "content": "ok"}, "finish_reason": "stop"},
			},
			"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1},
		}
	})
	llmSvc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{Name: "mock", URL: mockServer.URL, Format: llm.FormatOpenAI, IsLocal: true}},
		Primary:   "mock",
	}, store)
	if err != nil {
		t.Fatalf("llm: %v", err)
	}
	return New(PipelineDeps{
		Store:     store,
		LLM:       llmSvc,
		Injection: agent.NewInjectionDetector(),
		Executor:  &failingExecutor{err: execErr},
		Guards:    guards.DefaultGuardChain(),
	})
}

// A failing run returns a nil Outcome, which used to discard the session and turn at exactly the
// moment they mattered most: a caller holding only "guard tripped" cannot ask the database which
// tools ran, whether any of them committed a side effect, or what the agent achieved before it
// stopped. That is the Rule 14 shape -- a failure surface that records nothing about itself -- and
// the cron retry defect (KOP-100 (#334)) is what it cost: the scheduler could not tell a run that had sent an
// email from one that had done nothing, so it replayed both.
func TestRun_FailureCarriesTheTurnIdentity(t *testing.T) {
	pipe := failingPipeline(t, errors.New("guard tripped after the mail went out"))

	_, err := pipe.Run(context.Background(), PresetAPI(), Input{Content: "do the thing", AgentID: "a1"})
	if err == nil {
		t.Fatal("the executor failed; Run must return an error")
	}

	sessionID, turnID, ok := turndiag.TurnIdentity(err)
	if !ok {
		t.Fatalf("the failure carries no turn identity, so nothing can inspect what the turn did: %v", err)
	}
	if sessionID == "" {
		t.Error("session id is empty")
	}
	if turnID == "" {
		t.Error("turn id is empty: without it the tool_calls for this run cannot be found")
	}
}

// Unwrap has to keep working, or the annotation silently breaks every existing errors.Is in the
// codebase -- including the sentinel checks the pipeline itself relies on.
func TestRun_AnnotationPreservesTheUnderlyingError(t *testing.T) {
	sentinel := errors.New("the original cause")
	pipe := failingPipeline(t, sentinel)

	_, err := pipe.Run(context.Background(), PresetAPI(), Input{Content: "do the thing", AgentID: "a1"})
	if !errors.Is(err, sentinel) {
		t.Errorf("the underlying error must remain reachable by errors.Is, got %v", err)
	}
}

// A failure BEFORE a session exists (validation, injection defense, dedup) has no turn to name, and
// must report that honestly rather than handing back an empty id that reads like a real one.
func TestTurnIdentity_AbsentBeforeAnySessionExists(t *testing.T) {
	pipe := failingPipeline(t, errors.New("unused"))

	_, err := pipe.Run(context.Background(), PresetAPI(), Input{Content: "", AgentID: "a1"})
	if err == nil {
		t.Skip("empty input did not fail validation in this configuration")
	}
	if _, _, ok := turndiag.TurnIdentity(err); ok {
		t.Error("a pre-session failure must not claim a turn identity")
	}
}
