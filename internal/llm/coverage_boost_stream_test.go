// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// Client.Stream with httptest SSE (service.go Stream path — 0%)
// ---------------------------------------------------------------------------

func TestClient_Stream_SSE(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\" world\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer ts.Close()

	client, _ := NewClientWithHTTP(&Provider{
		Name: "stream-test", URL: ts.URL, Format: FormatOpenAI,
	}, ts.Client())

	chunks, errs := client.Stream(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})

	var content strings.Builder
	for chunk := range chunks {
		content.WriteString(chunk.Delta)
	}
	select {
	case err := <-errs:
		if err != nil {
			t.Errorf("stream error: %v", err)
		}
	default:
	}
	if content.String() != "Hello world" {
		t.Errorf("streamed = %q", content.String())
	}
}

func TestClient_Stream_Error(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		_, _ = fmt.Fprint(w, "server error")
	}))
	defer ts.Close()

	client, _ := NewClientWithHTTP(&Provider{
		Name: "stream-err", URL: ts.URL, Format: FormatOpenAI,
	}, ts.Client())

	_, errs := client.Stream(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})

	err := <-errs
	if err == nil {
		t.Error("expected stream error for 500")
	}
}

// ---------------------------------------------------------------------------
// Service.Stream (service.go:235 — 0%)
// ---------------------------------------------------------------------------

func TestService_Stream_WithMockProvider(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"streamed\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer ts.Close()

	client, _ := NewClientWithHTTP(&Provider{
		Name: "stream-svc", URL: ts.URL, Format: FormatOpenAI,
	}, ts.Client())

	svc, _ := NewService(ServiceConfig{Primary: "stream-svc"}, nil)
	svc.providers["stream-svc"] = client

	chunks, errs := svc.Stream(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "stream test"}},
	})

	var content strings.Builder
	for chunk := range chunks {
		content.WriteString(chunk.Delta)
	}
	select {
	case err := <-errs:
		if err != nil {
			t.Errorf("stream error: %v", err)
		}
	default:
	}
	if content.String() != "streamed" {
		t.Errorf("content = %q", content.String())
	}
}

func TestService_Stream_NoProviders(t *testing.T) {
	svc, _ := NewService(ServiceConfig{}, nil)

	_, errs := svc.Stream(context.Background(), &Request{
		Model: "gpt-4", Messages: []Message{{Role: "user", Content: "test"}},
	})

	err := <-errs
	if err == nil {
		t.Error("expected error when no providers available")
	}
}

// ---------------------------------------------------------------------------
// recordCost (service.go:398 — 28.6%)
// ---------------------------------------------------------------------------

func TestService_RecordCost_NilStore(t *testing.T) {
	svc, _ := NewService(ServiceConfig{
		Providers: []Provider{{Name: "p", URL: "http://test", Format: FormatOpenAI, IsLocal: true}},
	}, nil)

	// Should not panic with nil store.
	svc.recordCost(context.Background(), "p", &Response{
		ID: "test", Model: "gpt-4", Usage: Usage{InputTokens: 10, OutputTokens: 5},
	})
}

func TestService_RecordCost_UnknownProvider(t *testing.T) {
	svc, _ := NewService(ServiceConfig{}, nil)
	// Should not panic with unknown provider.
	svc.recordCost(context.Background(), "nonexistent", &Response{})
}

// ---------------------------------------------------------------------------
// Client.chatURL query auth mode (client.go:260)
// ---------------------------------------------------------------------------

func TestClient_ChatURL_QueryAuth(t *testing.T) {
	client := &Client{
		provider: &Provider{URL: "http://test.com", Format: FormatOpenAI, AuthMode: "query"},
		apiKey:   "my-key",
	}
	url := client.chatURL()
	if !strings.Contains(url, "api_key=my-key") {
		t.Errorf("query auth not in URL: %s", url)
	}
}

func TestClient_ChatURL_QueryAuth_ExistingParams(t *testing.T) {
	client := &Client{
		provider: &Provider{URL: "http://test.com", Format: FormatOpenAI, AuthMode: "query", ChatPath: "/v1/chat?foo=bar"},
		apiKey:   "my-key",
	}
	url := client.chatURL()
	if !strings.Contains(url, "&api_key=my-key") {
		t.Errorf("query auth not appended correctly: %s", url)
	}
}

func TestClient_ChatURL_OpenAIResponses(t *testing.T) {
	client := &Client{provider: &Provider{URL: "http://test.com", Format: FormatOpenAIResponses}}
	url := client.chatURL()
	if !strings.HasSuffix(url, "/v1/responses") {
		t.Errorf("url = %s", url)
	}
}

func TestClient_ChatURL_DeepSeekProviderPath(t *testing.T) {
	client := &Client{provider: &Provider{
		URL:      "https://api.deepseek.com",
		Format:   FormatOpenAI,
		ChatPath: "/chat/completions",
	}}
	if got := client.chatURL(); got != "https://api.deepseek.com/chat/completions" {
		t.Errorf("DeepSeek chat URL = %q", got)
	}
}

// ---------------------------------------------------------------------------
// Client.setHeaders: query auth mode (should skip auth header), extra headers, custom auth header
// ---------------------------------------------------------------------------

func TestClient_SetHeaders_QueryAuth(t *testing.T) {
	client := &Client{
		provider: &Provider{Format: FormatOpenAI, AuthMode: "query"},
		apiKey:   "sk-test",
	}
	req, _ := http.NewRequest("POST", "http://test.com", nil)
	client.setHeaders(req)
	// Should NOT set Authorization header when AuthMode is "query".
	if req.Header.Get("Authorization") != "" {
		t.Error("should not set Authorization in query auth mode")
	}
}

func TestClient_SetHeaders_ExtraHeaders(t *testing.T) {
	client := &Client{
		provider: &Provider{
			Format:       FormatOpenAI,
			ExtraHeaders: map[string]string{"X-Custom": "val", "X-Other": "val2"},
		},
	}
	req, _ := http.NewRequest("POST", "http://test.com", nil)
	client.setHeaders(req)
	if req.Header.Get("X-Custom") != "val" || req.Header.Get("X-Other") != "val2" {
		t.Error("extra headers not set")
	}
}

func TestClient_SetHeaders_CustomAuthHeader(t *testing.T) {
	client := &Client{
		provider: &Provider{Format: FormatOpenAI, AuthHeader: "X-My-Key"},
		apiKey:   "secret",
	}
	req, _ := http.NewRequest("POST", "http://test.com", nil)
	client.setHeaders(req)
	if req.Header.Get("X-My-Key") != "secret" {
		t.Errorf("custom auth header = %q", req.Header.Get("X-My-Key"))
	}
	// Should NOT set Bearer prefix for non-Authorization headers.
	if req.Header.Get("Authorization") != "" {
		t.Error("should not set Authorization when custom auth header is used")
	}
}
