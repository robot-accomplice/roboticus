package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// KOP-201. A request larger than the model's context window must be refused BEFORE it is
// dispatched. Recorded failure, ~/.kopos/state.db turn_diagnostic_events, turn
// 0b059fbf0e0c43c7ba909d0075e5bf5e:
//
//	{"error":{"code":400,"message":"request (549666 tokens) exceeds the available context size
//	(16384 tokens), try increasing it","type":"exceed_context_size_error",
//	"n_prompt_tokens":549666,"n_ctx":16384}}
//
// The provider did the arithmetic the framework never did.
func TestComplete_RefusesRequestLargerThanContextWindow(t *testing.T) {
	var dispatched atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dispatched.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","model":"qwen2.5-3b","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer srv.Close()

	svc, err := NewService(ServiceConfig{
		Providers: []Provider{{Name: "stub", URL: srv.URL, Format: FormatOpenAI, IsLocal: true}},
		Primary:   "stub/qwen2.5-3b",
	}, nil)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}

	window := ContextWindowForModel("qwen2.5-3b")
	if window <= 0 {
		t.Fatalf("precondition: qwen2.5-3b must have a known window, got %d", window)
	}
	// 262144 characters at the estimator's own 4-chars-per-token ratio is about 65536
	// tokens: twice the 32768-token window.
	oversized := strings.Repeat("a ", window*4)

	_, err = svc.Complete(context.Background(), &Request{
		Model:    "stub/qwen2.5-3b",
		Messages: []Message{{Role: "user", Content: oversized}},
	})

	if n := dispatched.Load(); n != 0 {
		t.Fatalf("an oversized request reached the provider %d time(s): nothing checks size against the %d-token window before dispatch (err=%v)", n, window, err)
	}
}
