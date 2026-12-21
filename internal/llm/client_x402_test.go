package llm

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

// mockPaymentHandler is a test double for PaymentHandler.
type mockPaymentHandler struct {
	header string
	err    error
	calls  atomic.Int32
}

func (m *mockPaymentHandler) HandlePayment(_ context.Context, _ []byte) (string, error) {
	m.calls.Add(1)
	return m.header, m.err
}

// mockHTTPSequence returns a sequence of responses, one per call.
type mockHTTPSequence struct {
	responses []mockHTTP
	idx       atomic.Int32
}

func (m *mockHTTPSequence) Do(_ *http.Request) (*http.Response, error) {
	i := int(m.idx.Add(1) - 1)
	if i >= len(m.responses) {
		return nil, fmt.Errorf("no more mock responses (called %d times)", i+1)
	}
	r := m.responses[i]
	if r.err != nil {
		return nil, r.err
	}
	return &http.Response{
		StatusCode: r.statusCode,
		Body:       io.NopCloser(strings.NewReader(r.body)),
		Header:     make(http.Header),
	}, nil
}

// headerCapturingHTTP wraps a mock sequence and captures headers from each request.
type headerCapturingHTTP struct {
	inner   *mockHTTPSequence
	headers []http.Header
}

func (h *headerCapturingHTTP) Do(req *http.Request) (*http.Response, error) {
	h.headers = append(h.headers, req.Header.Clone())
	return h.inner.Do(req)
}

func TestClient_Complete_402PaymentRetry(t *testing.T) {
	seq := &mockHTTPSequence{
		responses: []mockHTTP{
			{statusCode: 402, body: `{"amount":0.50,"recipient":"0xabc","chain_id":8453}`},
			{statusCode: 200, body: `{"id":"cmpl-1","model":"gpt-4","choices":[{"message":{"role":"assistant","content":"paid response"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3}}`},
		},
	}
	capture := &headerCapturingHTTP{inner: seq}

	handler := &mockPaymentHandler{header: "x402 amount=0.500000 recipient=0xabc auth=deadbeef"}

	client, _ := NewClientWithHTTP(&Provider{
		Name: "test", URL: "http://mock.test", Format: FormatOpenAI, X402Enabled: true,
	}, capture)
	client.SetPaymentHandler(handler)

	resp, err := client.Complete(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("expected success after payment retry, got: %v", err)
	}
	if resp.Content != "paid response" {
		t.Errorf("content = %q, want %q", resp.Content, "paid response")
	}
	if handler.calls.Load() != 1 {
		t.Errorf("payment handler called %d times, want 1", handler.calls.Load())
	}

	// Verify the retry request had the X-Payment header.
	if len(capture.headers) < 2 {
		t.Fatalf("expected 2 requests, got %d", len(capture.headers))
	}
	xPayment := capture.headers[1].Get("X-Payment")
	if xPayment == "" {
		t.Error("retry request missing X-Payment header")
	}

	// Verify the first request did NOT have X-Payment.
	if capture.headers[0].Get("X-Payment") != "" {
		t.Error("initial request should not have X-Payment header")
	}
}

func TestClient_Complete_402NoHandler(t *testing.T) {
	mock := &mockHTTP{
		statusCode: 402,
		body:       `{"amount":0.50,"recipient":"0xabc","chain_id":8453}`,
	}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "test", URL: "http://mock.test", Format: FormatOpenAI, X402Enabled: true,
	}, mock)
	// No payment handler set.

	_, err := client.Complete(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatal("expected error for 402 with no handler")
	}
	// Should fall through to parseErrorResponse which returns ErrCreditExhausted.
	if !strings.Contains(err.Error(), "credit") {
		t.Errorf("error = %q, want credit-related error", err)
	}
}

func TestClient_Complete_402PaymentFails(t *testing.T) {
	mock := &mockHTTP{
		statusCode: 402,
		body:       `{"amount":0.50,"recipient":"0xabc","chain_id":8453}`,
	}
	handler := &mockPaymentHandler{err: fmt.Errorf("insufficient balance")}

	client, _ := NewClientWithHTTP(&Provider{
		Name: "test", URL: "http://mock.test", Format: FormatOpenAI, X402Enabled: true,
	}, mock)
	client.SetPaymentHandler(handler)

	_, err := client.Complete(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatal("expected error when payment fails")
	}
	if !strings.Contains(err.Error(), "insufficient balance") {
		t.Errorf("error = %q, want 'insufficient balance'", err)
	}
}

func TestClient_Complete_402OnlyOneRetry(t *testing.T) {
	// Both responses are 402 -- should only retry once, then return error.
	seq := &mockHTTPSequence{
		responses: []mockHTTP{
			{statusCode: 402, body: `{"amount":0.50,"recipient":"0xabc","chain_id":8453}`},
			{statusCode: 402, body: `{"amount":0.50,"recipient":"0xabc","chain_id":8453}`},
		},
	}
	handler := &mockPaymentHandler{header: "x402 amount=0.500000 recipient=0xabc auth=deadbeef"}

	client, _ := NewClientWithHTTP(&Provider{
		Name: "test", URL: "http://mock.test", Format: FormatOpenAI, X402Enabled: true,
	}, seq)
	client.SetPaymentHandler(handler)

	_, err := client.Complete(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatal("expected error when retry also returns 402")
	}
	// Payment handler should only be called once (for the first 402).
	if handler.calls.Load() != 1 {
		t.Errorf("payment handler called %d times, want exactly 1", handler.calls.Load())
	}
}

func TestClient_Stream_402PaymentRetry(t *testing.T) {
	seq := &mockHTTPSequence{
		responses: []mockHTTP{
			{statusCode: 402, body: `{"amount":0.25,"recipient":"0xdef","chain_id":8453}`},
			{statusCode: 200, body: "data: {\"choices\":[{\"delta\":{\"content\":\"streamed\"},\"finish_reason\":null}]}\n\ndata: [DONE]\n\n"},
		},
	}
	handler := &mockPaymentHandler{header: "x402 amount=0.250000 recipient=0xdef auth=cafe"}

	client, _ := NewClientWithHTTP(&Provider{
		Name: "test", URL: "http://mock.test", Format: FormatOpenAI, X402Enabled: true,
	}, seq)
	client.SetPaymentHandler(handler)

	chunks, errs := client.Stream(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})

	var content string
	for chunk := range chunks {
		content += chunk.Delta
	}
	for err := range errs {
		t.Fatalf("unexpected stream error: %v", err)
	}
	if content != "streamed" {
		t.Errorf("streamed content = %q, want %q", content, "streamed")
	}
	if handler.calls.Load() != 1 {
		t.Errorf("payment handler called %d times, want 1", handler.calls.Load())
	}
}

// TestClient_Complete_402NotX402EnabledIsCreditExhausted pins the v1.3.6 fix: a 402
// from a provider NOT opted into x402 (a standard keyed provider like DeepSeek
// returning "out of credits") must NOT trigger the payment handler — it maps to
// ErrCreditExhausted. Otherwise a routine out-of-credits 402 attempts an on-chain
// wallet payment (the prod "x402: invalid amount: 0.000000" outage cascade).
func TestClient_Complete_402NotX402EnabledIsCreditExhausted(t *testing.T) {
	mock := &mockHTTP{statusCode: 402, body: `{"error":{"message":"Insufficient Balance"}}`}
	handler := &mockPaymentHandler{header: "should-not-be-used"}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "deepseek", URL: "http://mock.test", Format: FormatOpenAI,
		// X402Enabled deliberately false (default): a keyed provider, not pay-per-call.
	}, mock)
	client.SetPaymentHandler(handler)

	_, err := client.Complete(context.Background(), &Request{
		Model:    "deepseek/deepseek-v4-pro",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatal("expected error for a 402 from a non-x402 provider")
	}
	if handler.calls.Load() != 0 {
		t.Errorf("payment handler must NOT fire for a non-x402 provider's 402; called %d times", handler.calls.Load())
	}
	if !strings.Contains(err.Error(), "credit") {
		t.Errorf("402 from a keyed provider must map to ErrCreditExhausted; got %q", err)
	}
}

// TestClient_Stream_402NotX402EnabledNoPayment pins the ABORT dealbreaker fix: the
// STREAMING path must apply the same x402 gate as the non-streaming path — a 402 from
// a provider NOT opted into x402 must NOT trigger a wallet payment (it is "out of
// credits"). The streaming path previously checked only paymentHandler != nil.
func TestClient_Stream_402NotX402EnabledNoPayment(t *testing.T) {
	mock := &mockHTTP{statusCode: 402, body: `{"error":{"message":"Insufficient Balance"}}`}
	handler := &mockPaymentHandler{header: "should-not-be-used"}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "deepseek", URL: "http://mock.test", Format: FormatOpenAI,
		// X402Enabled deliberately false (default): a keyed provider, not pay-per-call.
	}, mock)
	client.SetPaymentHandler(handler)

	chunks, errs := client.Stream(context.Background(), &Request{
		Model: "deepseek/deepseek-v4-pro", Messages: []Message{{Role: "user", Content: "hi"}},
	})
	for chunk := range chunks {
		_ = chunk
	}
	var gotErr bool
	for range errs {
		gotErr = true
	}
	if !gotErr {
		t.Fatal("expected a stream error for a non-x402 provider's 402")
	}
	if handler.calls.Load() != 0 {
		t.Errorf("payment handler must NOT fire on the stream path for a non-x402 provider; called %d", handler.calls.Load())
	}
}
