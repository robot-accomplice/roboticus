package memory

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

func TestServiceDistiller_SystemUserSplitAndNoiseSkip(t *testing.T) {
	store := testutil.TempStore(t)
	calls := 0
	var capturedMsgs []any

	mockLLM := testutil.MockLLMServer(t, func(body map[string]any) (int, any) {
		calls++
		capturedMsgs, _ = body["messages"].([]any)
		return 200, map[string]any{
			"id":    "mock-distill",
			"model": "test-model",
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": "Distilled lesson."},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 30, "completion_tokens": 5, "total_tokens": 35},
		}
	})

	llmSvc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{
			Name: "mock", URL: mockLLM.URL, Format: llm.FormatOpenAI,
			IsLocal: true, ChatPath: "/v1/chat/completions", AuthHeader: "Bearer",
		}},
		Primary: "mock/test-model",
	}, store)
	if err != nil {
		t.Fatalf("create llm service: %v", err)
	}

	d := &ServiceDistiller{LLMSvc: llmSvc, MaxEventChars: 40}

	// Trivial error/empty cluster must skip without calling the LLM.
	if _, err := d.Distill(context.Background(), []string{
		"read_inbox: No emails found in the last 3 days.",
		"http_fetch: HTTP 403 Forbidden - Request unsuccessful.",
	}); !errors.Is(err, ErrTrivialDistillCluster) {
		t.Fatalf("expected ErrTrivialDistillCluster, got %v", err)
	}
	if calls != 0 {
		t.Fatalf("expected 0 LLM calls for trivial noise cluster, got %d", calls)
	}

	// Substantive cluster must send system + user messages and cap entry length.
	longEntry := "real operational finding " + strings.Repeat("x", 120)
	got, err := d.Distill(context.Background(), []string{longEntry})
	if err != nil {
		t.Fatalf("Distill substantive: %v", err)
	}
	if got != "Distilled lesson." {
		t.Fatalf("got %q, want %q", got, "Distilled lesson.")
	}
	if len(capturedMsgs) != 2 {
		t.Fatalf("expected 2 messages (system + user), got %d", len(capturedMsgs))
	}
	sysMsg := capturedMsgs[0].(map[string]any)
	usrMsg := capturedMsgs[1].(map[string]any)
	if sysMsg["role"] != "system" || usrMsg["role"] != "user" {
		t.Fatalf("roles = (%v, %v), want (system, user)", sysMsg["role"], usrMsg["role"])
	}
	if !strings.Contains(usrMsg["content"].(string), "...") {
		t.Fatalf("expected long entry truncated to MaxEventChars, got %q", usrMsg["content"])
	}
}
