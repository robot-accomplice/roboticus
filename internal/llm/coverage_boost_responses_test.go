// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"context"
	"encoding/json"
	"testing"
)

// ---------------------------------------------------------------------------
// marshalOpenAIResponses / unmarshalOpenAIResponsesResponse (client_formats.go:323,354 — 0%)
// ---------------------------------------------------------------------------

func TestClient_Complete_OpenAIResponses(t *testing.T) {
	mock := &mockHTTP{
		statusCode: 200,
		body: `{
			"id": "resp_test",
			"model": "gpt-4o",
			"status": "completed",
			"output": [
				{
					"type": "message",
					"content": [{"type": "output_text", "text": "Responses API output"}]
				}
			],
			"usage": {"input_tokens": 10, "output_tokens": 20}
		}`,
	}
	client, err := NewClientWithHTTP(&Provider{
		Name:   "test-responses",
		URL:    "http://mock.test",
		Format: FormatOpenAIResponses,
	}, mock)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := client.Complete(context.Background(), &Request{
		Model:    "gpt-4o",
		Messages: []Message{{Role: "user", Content: "hello"}},
	})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if resp.Content != "Responses API output" {
		t.Errorf("content = %q", resp.Content)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("finish_reason = %q, want stop", resp.FinishReason)
	}
	if resp.Usage.InputTokens != 10 || resp.Usage.OutputTokens != 20 {
		t.Errorf("usage = %+v", resp.Usage)
	}
}

func TestClient_Complete_OpenAIResponses_Incomplete(t *testing.T) {
	mock := &mockHTTP{
		statusCode: 200,
		body: `{
			"id": "resp_inc",
			"model": "gpt-4o",
			"status": "incomplete",
			"output": [
				{
					"type": "message",
					"content": [{"type": "output_text", "text": "partial"}]
				}
			],
			"usage": {"input_tokens": 5, "output_tokens": 2}
		}`,
	}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "test-responses", URL: "http://mock.test", Format: FormatOpenAIResponses,
	}, mock)

	resp, err := client.Complete(context.Background(), &Request{
		Model: "gpt-4o", Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if resp.FinishReason != "length" {
		t.Errorf("finish_reason = %q, want length", resp.FinishReason)
	}
}

func TestMarshalOpenAIResponses(t *testing.T) {
	client := &Client{provider: &Provider{Format: FormatOpenAIResponses}}
	temp := 0.7
	req := &Request{
		Model:       "gpt-4o",
		Messages:    []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		MaxTokens:   100,
		Temperature: &temp,
		Tools:       []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "test_tool"}}},
		Stream:      true,
	}
	data, err := client.marshalRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["model"] != "gpt-4o" {
		t.Errorf("model = %v", payload["model"])
	}
	if payload["max_output_tokens"] != float64(100) {
		t.Errorf("max_output_tokens = %v", payload["max_output_tokens"])
	}
	if payload["stream"] != true {
		t.Errorf("stream = %v", payload["stream"])
	}
	// Should have "input" instead of "messages".
	if payload["input"] == nil {
		t.Error("expected input field")
	}
	if payload["messages"] != nil {
		t.Error("should not have messages field")
	}
}

// ---------------------------------------------------------------------------
// Circuit breaker Stream path (circuit.go:296 — 0%)
// ---------------------------------------------------------------------------

func TestBreakerCompleter_Stream_Open(t *testing.T) {
	cb := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	cb.ForceOpen()

	inner := &fakeCompleter{}
	wrapped := WithBreaker(inner, cb)

	chunks, errs := wrapped.Stream(context.Background(), &Request{})
	// chunks should be closed immediately.
	_, ok := <-chunks
	if ok {
		t.Error("expected chunks to be closed")
	}
	// Should get an error.
	err := <-errs
	if err == nil {
		t.Error("expected error from open breaker")
	}
}

func TestBreakerCompleter_Stream_Closed(t *testing.T) {
	cb := NewCircuitBreaker(DefaultCircuitBreakerConfig())
	inner := &fakeCompleter{
		streamChunks: []StreamChunk{{Delta: "hello", FinishReason: "stop"}},
	}
	wrapped := WithBreaker(inner, cb)

	chunks, errs := wrapped.Stream(context.Background(), &Request{})
	var got []string
	for c := range chunks {
		got = append(got, c.Delta)
	}
	if len(got) != 1 || got[0] != "hello" {
		t.Errorf("chunks = %v", got)
	}
	select {
	case err := <-errs:
		if err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	default:
	}
}

// fakeCompleter for breaker stream tests.
type fakeCompleter struct {
	streamChunks []StreamChunk
}

func (fc *fakeCompleter) Complete(_ context.Context, _ *Request) (*Response, error) {
	return &Response{Content: "fake"}, nil
}

func (fc *fakeCompleter) Stream(_ context.Context, _ *Request) (<-chan StreamChunk, <-chan error) {
	ch := make(chan StreamChunk, len(fc.streamChunks))
	errs := make(chan error)
	for _, c := range fc.streamChunks {
		ch <- c
	}
	close(ch)
	close(errs)
	return ch, errs
}
