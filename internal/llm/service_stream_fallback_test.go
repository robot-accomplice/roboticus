package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServiceStream_FallsBackAfterPreChunkProviderFailure(t *testing.T) {
	var firstCalls, secondCalls int
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		firstCalls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = fmt.Fprint(w, `{"error":{"message":"Insufficient credits","code":402}}`)
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secondCalls++
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"fallback ok\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer second.Close()

	svc, err := NewService(ServiceConfig{
		Primary:   "openrouter/gpt-4o-mini",
		Fallbacks: []string{"deepseek/deepseek-chat"},
		Providers: []Provider{
			{Name: "openrouter", URL: first.URL, Format: FormatOpenAI},
			{Name: "deepseek", URL: second.URL, Format: FormatOpenAI},
		},
	}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	chunks, errs := svc.Stream(context.Background(), &Request{
		Model:    "openrouter/gpt-4o-mini",
		Messages: []Message{{Role: "user", Content: "hello"}},
	})
	var b strings.Builder
	for chunk := range chunks {
		b.WriteString(chunk.Delta)
	}
	if err := <-errs; err != nil {
		t.Fatalf("stream error: %v", err)
	}
	if got := b.String(); got != "fallback ok" {
		t.Fatalf("stream content = %q, want fallback ok", got)
	}
	if firstCalls != 1 || secondCalls != 1 {
		t.Fatalf("calls first=%d second=%d, want 1/1", firstCalls, secondCalls)
	}
	if !svc.breakers.Get("openrouter").IsCreditTripped() {
		t.Fatal("credit-exhausted streaming provider should trip credit breaker")
	}
}
