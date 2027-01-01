package llm

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
)

func TestReadOpenAISSEToResponse_ForwardsContentDeltasOnly(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"id":"1","model":"local-m","choices":[{"delta":{"reasoning_content":"hidden thought "}}]}`,
		`data: {"id":"1","model":"local-m","choices":[{"delta":{"content":"First sentence. "}}]}`,
		`data: {"id":"1","model":"local-m","choices":[{"delta":{"content":"Second sentence."},"finish_reason":"stop"}]}`,
		`data: [DONE]`,
	}, "\n") + "\n"

	var deltas []string
	ctx, cancel := context.WithCancel(core.WithTextDeltaCallback(context.Background(), func(d string) {
		deltas = append(deltas, d)
	}))
	defer cancel()

	c := &Client{provider: &Provider{Name: "llama-cpp", Format: "openai"}}
	resp, _, err := c.readOpenAISSEToResponse(ctx, cancel, strings.NewReader(sse), "local-m")
	if err != nil {
		t.Fatalf("readOpenAISSEToResponse error: %v", err)
	}
	if resp.Content != "First sentence. Second sentence." {
		t.Fatalf("unexpected content: %q", resp.Content)
	}
	if resp.ReasoningContent != "hidden thought " {
		t.Fatalf("unexpected reasoning: %q", resp.ReasoningContent)
	}
	got := strings.Join(deltas, "")
	if got != "First sentence. Second sentence." {
		t.Fatalf("expected only content deltas (never reasoning_content), got %q", got)
	}
}

func TestReadOpenAISSEToResponse_SuppressesDeltasWhenToolCallsPresent(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"id":"2","model":"local-m","choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc1","type":"function","function":{"name":"weather","arguments":"{}"}}]}}]}`,
		`data: {"id":"2","model":"local-m","choices":[{"delta":{"content":"ignored after tool call"},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}, "\n") + "\n"

	var deltas []string
	ctx, cancel := context.WithCancel(core.WithTextDeltaCallback(context.Background(), func(d string) {
		deltas = append(deltas, d)
	}))
	defer cancel()

	c := &Client{provider: &Provider{Name: "llama-cpp", Format: "openai"}}
	resp, _, err := c.readOpenAISSEToResponse(ctx, cancel, strings.NewReader(sse), "local-m")
	if err != nil {
		t.Fatalf("readOpenAISSEToResponse error: %v", err)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Function.Name != "weather" {
		t.Fatalf("expected 1 tool call, got %#v", resp.ToolCalls)
	}
	if len(deltas) != 0 {
		t.Fatalf("expected zero deltas once tool_calls started, got %#v", deltas)
	}
}
