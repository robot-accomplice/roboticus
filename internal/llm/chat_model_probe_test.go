package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestProbeBundledChatModel proves status/reporting can learn the model the sidecar is
// ACTUALLY serving (from its /v1/models), and fails closed when the sidecar is down so
// callers fall back to the configured name rather than reporting nothing.
func TestProbeBundledChatModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"Qwen2.5-3B-Instruct-Q4_K_M.gguf"}],"object":"list"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	got, ok := ProbeBundledChatModel(context.Background(), srv.URL, 2*time.Second)
	if !ok || got != "Qwen2.5-3B-Instruct-Q4_K_M.gguf" {
		t.Fatalf("probe = (%q, %v), want the served gguf id", got, ok)
	}

	// Unreachable sidecar -> fail closed (caller keeps the configured model name).
	if _, ok := ProbeBundledChatModel(context.Background(), "http://127.0.0.1:1", 200*time.Millisecond); ok {
		t.Fatal("unreachable sidecar must fail closed")
	}
	// Empty base URL -> fail closed.
	if _, ok := ProbeBundledChatModel(context.Background(), "  ", time.Second); ok {
		t.Fatal("empty base URL must fail closed")
	}
}
