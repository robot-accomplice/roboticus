package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"roboticus/internal/core"
)

type recordingHTTP struct {
	statusCode int
	body       string
	requests   []*http.Request
	bodies     []string
}

func (m *recordingHTTP) Do(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		body, _ := io.ReadAll(r.Body)
		m.bodies = append(m.bodies, string(body))
		r.Body = io.NopCloser(strings.NewReader(string(body)))
	}
	m.requests = append(m.requests, r.Clone(r.Context()))
	return &http.Response{
		StatusCode: m.statusCode,
		Body:       io.NopCloser(strings.NewReader(m.body)),
		Header:     make(http.Header),
	}, nil
}

type sequenceHTTP struct {
	statusCodes []int
	bodies      []string
	requests    []*http.Request
	requestBody []string
}

func (m *sequenceHTTP) Do(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		body, _ := io.ReadAll(r.Body)
		m.requestBody = append(m.requestBody, string(body))
		r.Body = io.NopCloser(strings.NewReader(string(body)))
	}
	m.requests = append(m.requests, r.Clone(r.Context()))
	idx := len(m.requests) - 1
	statusCode := http.StatusOK
	if idx < len(m.statusCodes) {
		statusCode = m.statusCodes[idx]
	}
	body := "{}"
	if idx < len(m.bodies) {
		body = m.bodies[idx]
	}
	return &http.Response{
		StatusCode: statusCode,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}, nil
}

func TestService_Complete_LiveCreditTrippedBreakerReturnsCreditError(t *testing.T) {
	client, _ := NewClientWithHTTP(&Provider{
		Name: "moonshot", URL: "http://moonshot", Format: FormatOpenAI,
	}, &recordingHTTP{statusCode: 200, body: `{}`})
	svc, _ := NewService(ServiceConfig{Primary: "moonshot/kimi-k2.6"}, nil)
	svc.providers["moonshot"] = client
	svc.breakers.Get("moonshot").RecordCreditError()

	_, err := svc.Complete(context.Background(), &Request{
		Model:    "moonshot/kimi-k2-turbo-preview",
		Messages: []Message{{Role: "user", Content: "test"}},
	})
	if !errors.Is(err, core.ErrCreditExhausted) {
		t.Fatalf("Complete() err = %v, want ErrCreditExhausted", err)
	}
}

func TestService_Complete_NoEscalateBypassesLiveBreakerState(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(*CircuitBreaker)
		calls     int
		wantState CircuitState
	}{
		{
			name:      "force-open",
			setup:     func(cb *CircuitBreaker) { cb.ForceOpen() },
			calls:     1,
			wantState: CircuitOpen,
		},
		{
			name:      "credit-tripped",
			setup:     func(cb *CircuitBreaker) { cb.RecordCreditError() },
			calls:     1,
			wantState: CircuitOpen,
		},
		{
			name:      "capacity-throttled",
			setup:     func(cb *CircuitBreaker) { cb.SetCapacityPressure(true) },
			calls:     2,
			wantState: CircuitHalfOpen,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := &recordingHTTP{
				statusCode: 200,
				body:       `{"id":"ok","model":"phi4-reasoning:14b","choices":[{"message":{"content":"measured response"},"finish_reason":"stop"}],"usage":{}}`,
			}
			client, _ := NewClientWithHTTP(&Provider{
				Name: "ollama", URL: "http://ollama", Format: FormatOpenAI,
			}, mock)
			svc, _ := NewService(ServiceConfig{Primary: "ollama/phi4-reasoning:14b"}, nil)
			svc.providers["ollama"] = client
			tc.setup(svc.breakers.Get("ollama"))

			for i := 0; i < tc.calls; i++ {
				resp, err := svc.Complete(context.Background(), &Request{
					Model:      "ollama/phi4-reasoning:14b",
					Messages:   []Message{{Role: "user", Content: "test " + string(rune('A'+i))}},
					NoEscalate: true,
				})
				if err != nil {
					t.Fatalf("Complete() err = %v, want direct measured provider call", err)
				}
				if resp.Content != "measured response" {
					t.Fatalf("response = %q, want measured response", resp.Content)
				}
			}
			if len(mock.requests) != tc.calls {
				t.Fatalf("provider requests = %d, want %d", len(mock.requests), tc.calls)
			}
			if svc.breakers.Get("ollama").State() != tc.wantState {
				t.Fatalf("no-escalate success mutated live breaker state")
			}
		})
	}
}

func TestService_Complete_NoEscalateFailureDoesNotMutateLiveBreaker(t *testing.T) {
	mock := &recordingHTTP{
		statusCode: 500,
		body:       `{"error":{"message":"runner failed"}}`,
	}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "ollama", URL: "http://ollama", Format: FormatOpenAI,
	}, mock)
	svc, _ := NewService(ServiceConfig{Primary: "ollama/phi4-reasoning:14b"}, nil)
	svc.providers["ollama"] = client

	_, err := svc.Complete(context.Background(), &Request{
		Model:      "ollama/phi4-reasoning:14b",
		Messages:   []Message{{Role: "user", Content: "test"}},
		NoEscalate: true,
	})
	if err == nil {
		t.Fatal("expected measured provider failure")
	}
	if len(mock.requests) != 1 {
		t.Fatalf("provider requests = %d, want 1", len(mock.requests))
	}
	if svc.breakers.Get("ollama").State() != CircuitClosed {
		t.Fatalf("no-escalate failure should not trip live breaker")
	}
	if !svc.breakers.Get("ollama").Allow() {
		t.Fatalf("no-escalate failure should leave live breaker allowing ordinary traffic")
	}
}

func TestService_Complete_WithMockProvider(t *testing.T) {
	mock := &mockHTTP{
		statusCode: 200,
		body: `{
			"id": "test",
			"model": "gpt-4",
			"choices": [{"message": {"role": "assistant", "content": "mock response"}, "finish_reason": "stop"}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 5}
		}`,
	}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "mock-provider", URL: "http://mock", Format: FormatOpenAI,
	}, mock)

	svc, _ := NewService(ServiceConfig{Primary: "mock-provider"}, nil)
	svc.providers["mock-provider"] = client

	resp, err := svc.Complete(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "hello"}},
	})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if resp.Content != "mock response" {
		t.Errorf("content = %q", resp.Content)
	}
}

func TestService_Complete_CacheHit(t *testing.T) {
	mock := &mockHTTP{
		statusCode: 200,
		body: `{
			"id": "test",
			"model": "gpt-4",
			"choices": [{"message": {"role": "assistant", "content": "cached"}, "finish_reason": "stop"}],
			"usage": {"prompt_tokens": 5, "completion_tokens": 2}
		}`,
	}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "cache-provider", URL: "http://mock", Format: FormatOpenAI,
	}, mock)

	svc, _ := NewService(ServiceConfig{Primary: "cache-provider"}, nil)
	svc.providers["cache-provider"] = client

	req := &Request{Model: "gpt-4", Messages: []Message{{Role: "user", Content: "test cache"}}}

	// First call — should populate cache.
	resp1, _ := svc.Complete(context.Background(), req)
	if resp1 == nil {
		t.Fatal("first call should succeed")
	}

	// Second call — should hit cache.
	resp2, _ := svc.Complete(context.Background(), req)
	if resp2 == nil {
		t.Fatal("second call should succeed (cache)")
	}
	if resp2.Content != "cached" {
		t.Errorf("cached content = %q", resp2.Content)
	}
}

func TestService_Complete_Fallback(t *testing.T) {
	failMock := &mockHTTP{statusCode: 500, body: "error"}
	successMock := &mockHTTP{
		statusCode: 200,
		body:       `{"id":"fb","model":"fallback","choices":[{"message":{"content":"fallback response"},"finish_reason":"stop"}],"usage":{}}`,
	}

	failClient, _ := NewClientWithHTTP(&Provider{
		Name: "primary", URL: "http://fail", Format: FormatOpenAI,
	}, failMock)
	successClient, _ := NewClientWithHTTP(&Provider{
		Name: "fallback", URL: "http://ok", Format: FormatOpenAI,
	}, successMock)

	svc, _ := NewService(ServiceConfig{
		Primary:   "primary",
		Fallbacks: []string{"fallback"},
	}, nil)
	svc.providers["primary"] = failClient
	svc.providers["fallback"] = successClient

	resp, err := svc.Complete(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "test"}},
	})
	if err != nil {
		t.Fatalf("should fallback: %v", err)
	}
	if resp.Content != "fallback response" {
		t.Errorf("content = %q", resp.Content)
	}
}

func TestService_Complete_NoEscalateSkipsFallbackChain(t *testing.T) {
	failMock := &mockHTTP{statusCode: 500, body: "error"}
	successMock := &mockHTTP{
		statusCode: 200,
		body:       `{"id":"fb","model":"fallback","choices":[{"message":{"content":"fallback response"},"finish_reason":"stop"}],"usage":{}}`,
	}

	failClient, _ := NewClientWithHTTP(&Provider{
		Name: "primary", URL: "http://fail", Format: FormatOpenAI,
	}, failMock)
	successClient, _ := NewClientWithHTTP(&Provider{
		Name: "fallback", URL: "http://ok", Format: FormatOpenAI,
	}, successMock)

	svc, _ := NewService(ServiceConfig{
		Primary:   "primary",
		Fallbacks: []string{"fallback"},
	}, nil)
	svc.providers["primary"] = failClient
	svc.providers["fallback"] = successClient

	_, err := svc.Complete(context.Background(), &Request{
		Model:      "gpt-4",
		Messages:   []Message{{Role: "user", Content: "test"}},
		NoEscalate: true,
	})
	if err == nil {
		t.Fatal("expected primary failure without fallback when NoEscalate is set")
	}
}

func TestService_Complete_NoEscalateExplicitModelDoesNotFallback(t *testing.T) {
	deepSeekHTTP := &recordingHTTP{
		statusCode: 400,
		body:       `{"error":{"message":"The reasoning_content in the thinking mode must be passed back to the API.","type":"invalid_request_error"}}`,
	}
	moonshotHTTP := &recordingHTTP{
		statusCode: 200,
		body:       `{"id":"ms","model":"kimi-k2.6","choices":[{"message":{"content":"fallback response"},"finish_reason":"stop"}],"usage":{}}`,
	}

	deepSeekClient, _ := NewClientWithHTTP(&Provider{
		Name: "deepseek", URL: "http://deepseek", Format: FormatOpenAI,
	}, deepSeekHTTP)
	moonshotClient, _ := NewClientWithHTTP(&Provider{
		Name: "moonshot", URL: "http://moonshot", Format: FormatOpenAI,
	}, moonshotHTTP)

	svc, _ := NewService(ServiceConfig{
		Primary:   "moonshot/kimi-k2.6",
		Fallbacks: []string{"moonshot/kimi-k2-turbo-preview"},
	}, nil)
	svc.providers["deepseek"] = deepSeekClient
	svc.providers["moonshot"] = moonshotClient

	_, err := svc.Complete(context.Background(), &Request{
		Model:      "deepseek/deepseek-v4-flash",
		Messages:   []Message{{Role: "user", Content: "test"}},
		NoEscalate: true,
	})
	if err == nil {
		t.Fatal("expected explicit measured model failure without fallback")
	}
	if strings.Contains(err.Error(), "all providers failed") {
		t.Fatalf("direct measured failure should preserve provider error, got %v", err)
	}
	if !strings.Contains(err.Error(), "provider deepseek returned 400") {
		t.Fatalf("direct measured failure = %v, want provider rejection detail", err)
	}
	if len(deepSeekHTTP.requests) != 1 {
		t.Fatalf("deepseek requests = %d, want 1", len(deepSeekHTTP.requests))
	}
	if len(moonshotHTTP.requests) != 0 {
		t.Fatalf("moonshot requests = %d, want 0 fallback requests", len(moonshotHTTP.requests))
	}
}

// Routing defect: a viable configured primary must not lose routing to the bundled
// floor merely for lacking efficacy evidence (the "primary configured but never
// runs" pattern). The floor is a last-resort safety net, not a metascore competitor.
func TestPreferConfiguredPrimaryOverFloor(t *testing.T) {
	configured := func(p string) bool { return p == "deepseek" || p == "moonshot" }

	// Router picked the bundled floor, but a viable configured cloud primary exists -> use the primary.
	if got := preferConfiguredPrimaryOverFloor("bundled-llama.cpp/Ministral-8B", "moonshot/kimi-k3", configured); got != "moonshot/kimi-k3" {
		t.Fatalf("floor must lose to a viable configured primary; got %q", got)
	}
	// Router picked a real (rated) model, not the floor -> keep the router's pick.
	if got := preferConfiguredPrimaryOverFloor("deepseek/deepseek-v4-flash", "moonshot/kimi-k3", configured); got != "deepseek/deepseek-v4-flash" {
		t.Fatalf("router's non-floor pick must stand; got %q", got)
	}
	// The primary IS itself a bundled/local route (operator wants local) -> don't override the floor pick.
	if got := preferConfiguredPrimaryOverFloor("bundled-llama.cpp/Ministral-8B", "bundled-llama.cpp/Qwen2.5-7B", configured); got != "bundled-llama.cpp/Ministral-8B" {
		t.Fatalf("a local/floor primary must not trigger the override; got %q", got)
	}
	// Primary's provider is not configured (no key) -> leave the router's pick (fallback chain handles it).
	if got := preferConfiguredPrimaryOverFloor("bundled-llama.cpp/Ministral-8B", "xai/grok", configured); got != "bundled-llama.cpp/Ministral-8B" {
		t.Fatalf("an unconfigured primary must not override; got %q", got)
	}
	// No primary configured -> unchanged.
	if got := preferConfiguredPrimaryOverFloor("bundled-llama.cpp/Ministral-8B", "", configured); got != "bundled-llama.cpp/Ministral-8B" {
		t.Fatalf("empty primary must be a no-op; got %q", got)
	}
}
