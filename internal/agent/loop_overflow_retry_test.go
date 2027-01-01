package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

type overflowOnceLLM struct {
	calls     int
	msgCounts []int
}

func (o *overflowOnceLLM) Complete(_ context.Context, req *llm.Request) (*llm.Response, error) {
	o.calls++
	o.msgCounts = append(o.msgCounts, len(req.Messages))
	if o.calls == 1 {
		return nil, core.NewError(core.ErrContextCapacity, "request exceeds maximum context length")
	}
	return &llm.Response{
		Content:      "Recovered after compacting history.",
		FinishReason: "stop",
		Model:        "test-model",
		Provider:     "test-provider",
	}, nil
}

func (o *overflowOnceLLM) Stream(_ context.Context, _ *llm.Request) (<-chan llm.StreamChunk, <-chan error) {
	ch := make(chan llm.StreamChunk)
	close(ch)
	errCh := make(chan error, 1)
	close(errCh)
	return ch, errCh
}

func TestLoopThink_CompactsAndRetriesOnceOnContextOverflow(t *testing.T) {
	fake := &overflowOnceLLM{}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     fake,
		Context: NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-overflow", "agent-1", "test")
	sess.AddUserMessage("First long request " + strings.Repeat("alpha ", 120))
	sess.AddAssistantMessage("First long reply "+strings.Repeat("beta ", 200), nil)
	sess.AddUserMessage("Second long request " + strings.Repeat("gamma ", 120))
	sess.AddAssistantMessage("Second long reply "+strings.Repeat("delta ", 200), nil)
	sess.AddUserMessage("Final question: what is the status?")

	action, err := loop.think(context.Background(), sess)
	if err != nil {
		t.Fatalf("expected overflow retry to succeed, got err: %v", err)
	}
	if action != ActionFinish {
		t.Fatalf("action = %v, want ActionFinish", action)
	}
	if fake.calls != 2 {
		t.Fatalf("expected exactly 2 LLM calls (initial overflow + 1 compacted retry), got %d", fake.calls)
	}
}
