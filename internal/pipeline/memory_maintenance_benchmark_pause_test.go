package pipeline

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// #222: While a `models exercise` benchmark run is active in state.db, background memory
// curation must not send requests to the shared chat server. Once the run completes,
// curation resumes normally.
func TestRunMemoryConsolidation_PausesWhileExerciseRunIsActive(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed a principal session and an answered user message eligible for fact extraction.
	at := time.Now().Add(-5 * time.Minute)
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES ('sess-bench', 'agent-1', 'operator:1', 'active', ?, ?)`,
		at.Add(-time.Minute).UnixMilli(), at.UnixMilli(),
	); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES ('msg-bench-1', 'sess-bench', 'user', 'My server runs on port 8443.', ?)`,
		at.UnixMilli(),
	); err != nil {
		t.Fatalf("insert user message: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES ('msg-bench-2', 'sess-bench', 'assistant', 'Noted.', ?)`,
		at.Add(time.Minute).UnixMilli(),
	); err != nil {
		t.Fatalf("insert assistant message: %v", err)
	}

	var hits atomic.Int32
	mockLLM := testutil.MockLLMServer(t, func(body map[string]any) (int, any) {
		hits.Add(1)
		return 200, map[string]any{
			"id":    "mock-curation",
			"model": "test-model",
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": "NONE"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 2, "total_tokens": 12},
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

	opts := ConsolidationOpts{
		LLMService: llmSvc,
		FactExtraction: core.MemoryFactExtractionConfig{
			UnitsPerRun: 5,
		},
		PrincipalScope: func(scopeKey string) bool { return scopeKey == "operator:1" },
	}

	// Start an active exercise run in state.db.
	if err := db.InsertBaselineRun(ctx, store, db.BaselineRunRow{
		RunID: "bench-run-1", Initiator: "cli", Status: "running", ModelCount: 1,
		Models: []string{"mock/test-model"}, Iterations: 1,
	}); err != nil {
		t.Fatalf("InsertBaselineRun: %v", err)
	}

	// Curation must send ZERO requests to the chat server while the benchmark is running.
	_ = RunMemoryConsolidation(ctx, store, true, opts)
	if got := hits.Load(); got != 0 {
		t.Fatalf("background curation sent %d LLM request(s) while an exercise run was active; want 0", got)
	}

	// Finish the exercise run: curation must resume on the next pass.
	if err := db.CompleteBaselineRun(ctx, store, "bench-run-1", "completed", "", nil, nil); err != nil {
		t.Fatalf("CompleteBaselineRun: %v", err)
	}
	_ = RunMemoryConsolidation(ctx, store, true, opts)
	if got := hits.Load(); got == 0 {
		t.Fatal("background curation did not resume after the exercise run completed")
	}
}
