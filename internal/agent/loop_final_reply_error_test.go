package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"roboticus/internal/llm"
)

type errFinalReplyCompleter struct {
	err error
}

func (e errFinalReplyCompleter) Complete(_ context.Context, _ *llm.Request) (*llm.Response, error) {
	return nil, e.err
}

func (e errFinalReplyCompleter) Stream(_ context.Context, _ *llm.Request) (<-chan llm.StreamChunk, <-chan error) {
	ch := make(chan llm.StreamChunk)
	errs := make(chan error, 1)
	close(ch)
	errs <- e.err
	close(errs)
	return ch, errs
}

func TestLoop_PropagatesProviderErrorFromRequestFinalReply(t *testing.T) {
	providerErr := errors.New("network error: connection refused to local llama-server")
	l := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     errFinalReplyCompleter{err: providerErr},
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	sess := NewSession("sess-err-449", "agent-1", "Bot")
	sess.AddUserMessage("Review the repository.")
	sess.AddAssistantMessage("", []llm.ToolCall{{
		ID:       "c1",
		Type:     "function",
		Function: llm.ToolCallFunc{Name: "browser_navigate", Arguments: `{"url":"https://example.com"}`},
	}})
	sess.AddToolResult("c1", "browser_navigate", "Navigated.", false)

	// Simulate deadline/done path where finalizeContent triggers requestFinalReply and the provider fails.
	got, err := l.finalizeOnDeadline(context.Background(), sess, time.Minute)
	if got != "" {
		t.Fatalf("expected empty content on provider failure, got %q", got)
	}
	if !errors.Is(err, providerErr) {
		t.Fatalf("err = %v, want underlying providerErr (must not be masked as ErrEmptyResponse)", err)
	}
	if errors.Is(err, ErrEmptyResponse) {
		t.Fatalf("provider error must not be wrapped as ErrEmptyResponse: %v", err)
	}
}
