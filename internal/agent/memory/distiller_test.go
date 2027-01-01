package memory

import (
	"context"
	"fmt"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

func TestServiceDistiller_IntegrationWithMockLLM(t *testing.T) {
	store := testutil.TempStore(t)
	expected := "Nginx deployments require file ownership checks on config directories."

	mockLLM := testutil.MockLLMServer(t, func(body map[string]any) (int, any) {
		return 200, map[string]any{
			"id":    "mock-1",
			"model": "test-model",
			"choices": []map[string]any{{
				"message": map[string]any{
					"role":    "assistant",
					"content": expected,
				},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 50, "completion_tokens": 20, "total_tokens": 70},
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

	distiller := &ServiceDistiller{LLMSvc: llmSvc}
	result, err := distiller.Distill(context.Background(), []string{
		"deployment failed — permission denied on /etc/nginx",
		"sudo chown fixed the nginx config ownership",
		"deployment succeeded after fixing permissions",
	})
	if err != nil {
		t.Fatalf("Distill() error: %v", err)
	}
	if result != expected {
		t.Errorf("expected %q, got %q", expected, result)
	}
}

func TestBackgroundCurationCallersTagLLMCaller(t *testing.T) {
	store := testutil.TempStore(t)
	mockLLM := testutil.MockLLMServer(t, func(body map[string]any) (int, any) {
		return 200, map[string]any{
			"id":    "mock-caller",
			"model": "test-model",
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": "Fact: test."},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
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

	var callers []string
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	distiller := &ServiceDistiller{LLMSvc: llmSvc}
	if _, err := distiller.Distill(ctx, []string{"event 1", "event 2"}); err != nil {
		t.Fatalf("Distill: %v", err)
	}
	extractor := &ServiceFactExtractor{LLMSvc: llmSvc}
	if _, err := extractor.ExtractFacts(ctx, FactRequest{
		System: "sys", User: "user", MaxTokens: 32, Caller: "memory_idle_review",
	}); err != nil {
		t.Fatalf("ExtractFacts explicit caller: %v", err)
	}
	if _, err := extractor.ExtractFacts(ctx, FactRequest{
		System: "sys", User: "user", MaxTokens: 32,
	}); err != nil {
		t.Fatalf("ExtractFacts fallback caller: %v", err)
	}

	for _, ev := range obs.events {
		if c, ok := ev.details["llm_caller"].(string); ok {
			callers = append(callers, c)
		}
	}
	for _, want := range []string{"memory_distillation", "memory_idle_review", "memory_curation"} {
		found := false
		for _, got := range callers {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected llm_caller %q in recorded events; got %v", want, callers)
		}
	}
	for _, got := range callers {
		if got == "" || got == "untagged" {
			t.Fatalf("background curation call must never be untagged; got %v", callers)
		}
	}
}

func TestServiceDistiller_LLMError_ReturnsError(t *testing.T) {
	store := testutil.TempStore(t)

	mockLLM := testutil.MockLLMServer(t, func(body map[string]any) (int, any) {
		return 500, map[string]any{"error": "internal server error"}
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

	distiller := &ServiceDistiller{LLMSvc: llmSvc}
	_, err = distiller.Distill(context.Background(), []string{"event 1", "event 2", "event 3"})
	if err == nil {
		t.Error("expected error from failing LLM, got nil")
	}
}

func TestServiceDistiller_NilService_ReturnsError(t *testing.T) {
	distiller := &ServiceDistiller{LLMSvc: nil}
	_, err := distiller.Distill(context.Background(), []string{"event"})
	if err == nil {
		t.Error("expected error for nil LLM service")
	}
}

func TestConsolidation_FullPipeline_WithServiceDistiller(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	distilled := "Server config permission issues require chown before deployment."

	mockLLM := testutil.MockLLMServer(t, func(body map[string]any) (int, any) {
		return 200, map[string]any{
			"id": "mock-1", "model": "test",
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": distilled},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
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

	// Seed similar-but-not-identical episodic entries (Jaccard > 0.5 but < 0.85).
	variants := []string{
		"deployment failed because of permission error on nginx config file in production environment",
		"deployment failed because of ownership error on apache config file in staging environment",
		"deployment failed because of access error on haproxy config file in development environment",
	}
	for _, v := range variants {
		_, _ = store.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content, importance) VALUES (?, 'tool_event', ?, 5)`,
			db.NewID(), v)
	}

	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.Distiller = &ServiceDistiller{LLMSvc: llmSvc}
	report := pipe.Run(ctx, store)

	if report.Promoted < 1 {
		t.Errorf("expected at least 1 promotion, got %d", report.Promoted)
	}

	// Verify the semantic value is the LLM-distilled output.
	var value string
	err = store.QueryRowContext(ctx,
		`SELECT value FROM semantic_memory WHERE state_reason = 'promoted from episodic'`).Scan(&value)
	if err != nil {
		t.Fatalf("query promoted semantic: %v", err)
	}
	if value != distilled {
		t.Errorf("expected distilled value %q, got %q", distilled, value)
	}
	t.Logf("✓ End-to-end: episodic group → LLM distillation → semantic fact: %q", value)
}

func TestServiceDistiller_PromptContainsAllEntries(t *testing.T) {
	store := testutil.TempStore(t)
	var receivedPrompt string

	mockLLM := testutil.MockLLMServer(t, func(body map[string]any) (int, any) {
		if msgs, ok := body["messages"].([]any); ok && len(msgs) > 0 {
			if msg, ok := msgs[len(msgs)-1].(map[string]any); ok {
				receivedPrompt, _ = msg["content"].(string)
			}
		}
		return 200, map[string]any{
			"id": "mock-1", "model": "test",
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": "distilled fact"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
		}
	})

	llmSvc, _ := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{
			Name: "mock", URL: mockLLM.URL, Format: llm.FormatOpenAI,
			IsLocal: true, ChatPath: "/v1/chat/completions", AuthHeader: "Bearer",
		}},
		Primary: "mock/test-model",
	}, store)

	distiller := &ServiceDistiller{LLMSvc: llmSvc}
	entries := []string{"event alpha", "event beta", "event gamma"}
	_, _ = distiller.Distill(context.Background(), entries)

	for i, e := range entries {
		expected := fmt.Sprintf("%d. %s", i+1, e)
		if !containsSubstr(receivedPrompt, expected) {
			t.Errorf("prompt should contain %q, got: %s", expected, receivedPrompt[:200])
		}
	}
}

type failingCountDistiller struct {
	calls int
}

func (f *failingCountDistiller) Distill(_ context.Context, _ []string) (string, error) {
	f.calls++
	return "", fmt.Errorf("distillation returned empty response")
}

// A failing distiller must still be bounded by MaxDistillPerRun attempts rather than
// looping over every candidate group every hour (observed: 43 failed calls/hour when
// thinking models exhausted MaxTokens=100 in reasoning_content).
func TestEpisodicPromotion_BoundsFailedDistillAttempts(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed 4 distinct groups of 3 identical episodes each (4 > MaxDistillPerRun=2).
	for g := 0; g < 4; g++ {
		for k := 0; k < 3; k++ {
			id := fmt.Sprintf("ep-g%d-k%d", g, k)
			content := fmt.Sprintf("unique topic%dalpha recurring pattern%dbeta verified", g, g)
			if _, err := store.ExecContext(ctx,
				`INSERT INTO episodic_memory (id, classification, content, memory_state) VALUES (?, 'observation', ?, 'active')`,
				id, content,
			); err != nil {
				t.Fatal(err)
			}
		}
	}

	fd := &failingCountDistiller{}
	p := &ConsolidationPipeline{
		Distiller:        fd,
		MaxDistillPerRun: 2,
	}
	promoted, _ := p.episodicPromotion(ctx, store)
	if promoted != 0 {
		t.Fatalf("promoted = %d, want 0", promoted)
	}
	if fd.calls != 2 {
		t.Fatalf("distill attempts = %d, want 2 (bounded by MaxDistillPerRun even on error)", fd.calls)
	}
}
