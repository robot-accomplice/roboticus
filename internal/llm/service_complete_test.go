package llm

import (
	"context"
	"encoding/json"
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

func TestService_Complete_AutoDescribesImagesBeforeTextOnlyRoute(t *testing.T) {
	deepSeekHTTP := &recordingHTTP{
		statusCode: http.StatusOK,
		body:       `{"id":"deepseek-ok","model":"deepseek-v4-flash","choices":[{"message":{"content":"The image evidence describes a red mug on a desk."},"finish_reason":"stop"}],"usage":{}}`,
	}
	visionHTTP := &recordingHTTP{
		statusCode: http.StatusOK,
		body:       `{"id":"vision-ok","model":"gpt-4o-mini","choices":[{"message":{"content":"A red mug sits on a wooden desk."},"finish_reason":"stop"}],"usage":{}}`,
	}
	deepSeekClient, _ := NewClientWithHTTP(&Provider{
		Name:   "deepseek",
		URL:    "http://deepseek",
		Format: FormatOpenAI,
		Behavior: ProviderBehavior{
			RejectImageContent: true,
		},
	}, deepSeekHTTP)
	visionClient, _ := NewClientWithHTTP(&Provider{
		Name: "vision", URL: "http://vision", Format: FormatOpenAI,
	}, visionHTTP)

	svc, _ := NewService(ServiceConfig{
		Primary: "deepseek/deepseek-v4-flash",
		Multimodal: core.MultimodalConfig{
			VisionEnabled:      true,
			AutoDescribeImages: true,
			VisionModel:        "vision/gpt-4o-mini",
		},
	}, nil)
	svc.providers["deepseek"] = deepSeekClient
	svc.providers["vision"] = visionClient

	resp, err := svc.Complete(context.Background(), &Request{
		Messages: []Message{{
			Role: "user",
			ContentParts: []ContentPart{
				TextPart("What is visible here?"),
				ImageBase64Part(MediaTypeImageJPEG, "YWJj"),
			},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() err = %v, want vision preprocessing then text-only answer", err)
	}
	if resp.Content != "The image evidence describes a red mug on a desk." {
		t.Fatalf("response = %q", resp.Content)
	}
	if len(visionHTTP.bodies) != 1 {
		t.Fatalf("vision requests = %d, want 1", len(visionHTTP.bodies))
	}
	if !strings.Contains(visionHTTP.bodies[0], `"image_url"`) {
		t.Fatalf("vision request did not receive image evidence: %s", visionHTTP.bodies[0])
	}
	if len(deepSeekHTTP.bodies) != 1 {
		t.Fatalf("deepseek requests = %d, want 1", len(deepSeekHTTP.bodies))
	}
	if strings.Contains(deepSeekHTTP.bodies[0], `"image_url"`) {
		t.Fatalf("text-only downstream request still contains image payload: %s", deepSeekHTTP.bodies[0])
	}
	var downstream struct {
		Messages []struct {
			Content any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(deepSeekHTTP.bodies[0]), &downstream); err != nil {
		t.Fatalf("downstream request JSON: %v", err)
	}
	encoded, _ := json.Marshal(downstream.Messages)
	body := string(encoded)
	for _, want := range []string{
		"Runtime vision evidence",
		"authoritative for this turn",
		"Use this evidence as the visible content of the attached image",
		"A red mug sits on a wooden desk.",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("downstream request missing %q in generated vision evidence: %s", want, deepSeekHTTP.bodies[0])
		}
	}
	if strings.Contains(body, "no image was attached") {
		t.Fatalf("downstream request missing generated vision evidence: %s", deepSeekHTTP.bodies[0])
	}
}

func TestService_Complete_ReusesVisionEvidenceWithinSameTurn(t *testing.T) {
	deepSeekHTTP := &recordingHTTP{
		statusCode: http.StatusOK,
		body:       `{"id":"deepseek-ok","model":"deepseek-v4-pro","choices":[{"message":{"content":"The image evidence describes kayakers between limestone cliffs."},"finish_reason":"stop"}],"usage":{}}`,
	}
	visionHTTP := &recordingHTTP{
		statusCode: http.StatusOK,
		body:       `{"id":"vision-ok","model":"gemma3:4b-it-qat","choices":[{"message":{"content":"Two adults paddle a kayak on green-blue water between misty limestone cliffs."},"finish_reason":"stop"}],"usage":{}}`,
	}
	deepSeekClient, _ := NewClientWithHTTP(&Provider{
		Name:   "deepseek",
		URL:    "http://deepseek",
		Format: FormatOpenAI,
		Behavior: ProviderBehavior{
			RejectImageContent: true,
		},
	}, deepSeekHTTP)
	visionClient, _ := NewClientWithHTTP(&Provider{
		Name: "ollama", URL: "http://ollama", Format: FormatOpenAI,
	}, visionHTTP)

	svc, _ := NewService(ServiceConfig{
		Primary: "deepseek/deepseek-v4-pro",
		Multimodal: core.MultimodalConfig{
			VisionEnabled:      true,
			AutoDescribeImages: true,
			VisionModel:        "ollama/gemma3:4b-it-qat",
		},
	}, nil)
	svc.providers["deepseek"] = deepSeekClient
	svc.providers["ollama"] = visionClient

	ctx := core.WithTurnID(context.Background(), "turn-media-1")
	image := ImageBase64Part(MediaTypeImageJPEG, "a2F5YWstcGhvdG8=")
	for _, content := range []string{
		"What is visible in this photo?",
		"Verify the visible scene using the same photo.",
	} {
		resp, err := svc.Complete(ctx, &Request{
			Messages: []Message{{
				Role:         "user",
				ContentParts: []ContentPart{TextPart(content), image},
			}},
		})
		if err != nil {
			t.Fatalf("Complete(%q) err = %v", content, err)
		}
		if resp.Content == "" {
			t.Fatalf("Complete(%q) returned empty content", content)
		}
	}
	if len(deepSeekHTTP.bodies) != 2 {
		t.Fatalf("deepseek requests = %d, want 2 final route calls", len(deepSeekHTTP.bodies))
	}
	if len(visionHTTP.bodies) != 1 {
		t.Fatalf("vision preprocessing requests = %d, want 1 turn-scoped image interpretation", len(visionHTTP.bodies))
	}
}

func TestService_Complete_NoEscalateToolIncompatibleModelStripsToolsAndStillCallsTarget(t *testing.T) {
	ollamaHTTP := &recordingHTTP{
		statusCode: 200,
		body:       `{"id":"ok","model":"phi4-reasoning:14b","choices":[{"message":{"content":"measured response"},"finish_reason":"stop"}],"usage":{}}`,
	}
	ollamaClient, _ := NewClientWithHTTP(&Provider{
		Name: "ollama", URL: "http://ollama", Format: FormatOpenAI,
	}, ollamaHTTP)
	svc, _ := NewService(ServiceConfig{
		Primary:       "ollama/phi4-reasoning:14b",
		ToolBlocklist: []string{"phi4-reasoning"},
	}, nil)
	svc.providers["ollama"] = ollamaClient

	resp, err := svc.Complete(context.Background(), &Request{
		Model:      "ollama/phi4-reasoning:14b",
		Messages:   []Message{{Role: "user", Content: "test"}},
		Tools:      []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "list_tools"}}},
		NoEscalate: true,
	})
	if err != nil {
		t.Fatalf("Complete() err = %v, want measured target call", err)
	}
	if resp.Content != "measured response" {
		t.Fatalf("response = %q, want measured response", resp.Content)
	}
	if len(ollamaHTTP.requests) != 1 {
		t.Fatalf("ollama requests = %d, want 1", len(ollamaHTTP.requests))
	}
	if len(ollamaHTTP.bodies) != 1 {
		t.Fatalf("captured request bodies = %d, want 1", len(ollamaHTTP.bodies))
	}
	if strings.Contains(ollamaHTTP.bodies[0], `"tools"`) {
		t.Fatalf("no-escalate tool-incompatible request still included tools: %s", ollamaHTTP.bodies[0])
	}
}

func TestService_Complete_NoEscalateRetriesSameTargetWithoutToolsAfterProviderRejection(t *testing.T) {
	ollamaHTTP := &sequenceHTTP{
		statusCodes: []int{400, 200},
		bodies: []string{
			`{"error":{"message":"registry.ollama.ai/library/phi4-reasoning:14b does not support tools","type":"invalid_request_error"}}`,
			`{"id":"ok","model":"phi4-reasoning:14b","choices":[{"message":{"content":"measured without tools"},"finish_reason":"stop"}],"usage":{}}`,
		},
	}
	ollamaClient, _ := NewClientWithHTTP(&Provider{
		Name: "ollama", URL: "http://ollama", Format: FormatOpenAI,
	}, ollamaHTTP)
	svc, _ := NewService(ServiceConfig{
		Primary: "ollama/phi4-reasoning:14b",
	}, nil)
	svc.providers["ollama"] = ollamaClient

	resp, err := svc.Complete(context.Background(), &Request{
		Model:      "ollama/phi4-reasoning:14b",
		Messages:   []Message{{Role: "user", Content: "test"}},
		Tools:      []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "list_tools"}}},
		NoEscalate: true,
	})
	if err != nil {
		t.Fatalf("Complete() err = %v, want same-target retry success", err)
	}
	if resp.Content != "measured without tools" {
		t.Fatalf("response = %q, want same-target retry response", resp.Content)
	}
	if len(ollamaHTTP.requests) != 2 {
		t.Fatalf("ollama requests = %d, want initial request plus same-target retry", len(ollamaHTTP.requests))
	}
	if len(ollamaHTTP.requestBody) != 2 {
		t.Fatalf("captured request bodies = %d, want 2", len(ollamaHTTP.requestBody))
	}
	if !strings.Contains(ollamaHTTP.requestBody[0], `"tools"`) {
		t.Fatalf("initial measured request did not include tools: %s", ollamaHTTP.requestBody[0])
	}
	if strings.Contains(ollamaHTTP.requestBody[1], `"tools"`) {
		t.Fatalf("same-target retry still included tools: %s", ollamaHTTP.requestBody[1])
	}
}

func TestModelSupportsTools_UsesConfiguredPolicyOnly(t *testing.T) {
	model := "ollama/phi4-reasoning:14b"
	if !modelSupportsTools(model, nil, nil) {
		t.Fatalf("unknown model was treated as tool-incompatible without configured policy")
	}
	if modelSupportsTools(model, nil, []string{"phi4-reasoning"}) {
		t.Fatalf("configured blocklist did not mark model as tool-incompatible")
	}
	if !modelSupportsTools(model, []string{"phi4-reasoning"}, []string{"phi4-reasoning"}) {
		t.Fatalf("configured allowlist should override configured blocklist")
	}
}

func TestService_Complete_RoutedOpenRouterNamespacePreservesOuterProvider(t *testing.T) {
	openRouterHTTP := &recordingHTTP{
		statusCode: 200,
		body:       `{"id":"or","model":"openai/gpt-4o-mini","choices":[{"message":{"content":"openrouter response"},"finish_reason":"stop"}],"usage":{}}`,
	}
	openAIHTTP := &recordingHTTP{
		statusCode: 401,
		body:       `{"error":{"message":"missing key"}}`,
	}

	openRouterClient, _ := NewClientWithHTTP(&Provider{
		Name: "openrouter", URL: "http://openrouter", Format: FormatOpenAI,
	}, openRouterHTTP)
	openAIClient, _ := NewClientWithHTTP(&Provider{
		Name: "openai", URL: "http://openai", Format: FormatOpenAI,
	}, openAIHTTP)

	svc, _ := NewService(ServiceConfig{
		Primary: "openrouter/openai/gpt-4o-mini",
		Providers: []Provider{
			{Name: "openrouter", URL: "http://openrouter", Format: FormatOpenAI},
			{Name: "openai", URL: "http://openai", Format: FormatOpenAI},
		},
	}, nil)
	svc.providers["openrouter"] = openRouterClient
	svc.providers["openai"] = openAIClient

	resp, err := svc.Complete(context.Background(), &Request{
		Messages: []Message{{Role: "user", Content: "hello"}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Content != "openrouter response" {
		t.Fatalf("resp.Content = %q, want openrouter response", resp.Content)
	}
	if len(openRouterHTTP.requests) != 1 {
		t.Fatalf("openrouter requests = %d, want 1", len(openRouterHTTP.requests))
	}
	if len(openAIHTTP.requests) != 0 {
		t.Fatalf("openai requests = %d, want 0", len(openAIHTTP.requests))
	}
}

func TestService_Complete_AllProvidersFail(t *testing.T) {
	failMock := &mockHTTP{statusCode: 500, body: "error"}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "only", URL: "http://fail", Format: FormatOpenAI,
	}, failMock)

	svc, _ := NewService(ServiceConfig{Primary: "only"}, nil)
	svc.providers["only"] = client

	_, err := svc.Complete(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "test"}},
	})
	if err == nil {
		t.Error("should fail when all providers fail")
	}
}
