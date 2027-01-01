package llm

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"roboticus/internal/db"
)

// tempStore creates an in-memory SQLite store for testing (avoids import cycle with testutil).
func tempStore(t *testing.T) *db.Store {
	t.Helper()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// ---------------------------------------------------------------------------
// Cache L2 path: Get and Put with SQLite store (cache.go:65,127)
// ---------------------------------------------------------------------------

func TestService_RecordCost_WithStore(t *testing.T) {
	store := tempStore(t)

	svc, _ := NewService(ServiceConfig{
		Providers: []Provider{{Name: "cost-p", URL: "http://test", Format: FormatOpenAI, IsLocal: true,
			CostPerInputTok: 0.001, CostPerOutputTok: 0.002}},
	}, store)

	resp := &Response{
		ID:    "cost-test",
		Model: "gpt-4",
		Usage: Usage{InputTokens: 100, OutputTokens: 50},
	}

	svc.recordCostWithMeta(context.Background(), "cost-p", resp, CostMetadata{})

	// Verify the cost was recorded.
	var count int
	err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM inference_costs WHERE model = 'cost-p/gpt-4'`).Scan(&count)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if count != 1 {
		t.Errorf("expected 1 cost record, got %d", count)
	}
}

// ---------------------------------------------------------------------------
// QualityTracker.SeedFromHistory with SQLite.
// ---------------------------------------------------------------------------

func TestQualityTracker_SeedFromHistory_WithStore(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()

	// Insert scored inference history. The tracker should use persisted
	// quality scores and canonical model keys.
	for i := 0; i < 5; i++ {
		_, err := store.ExecContext(ctx,
			`INSERT INTO inference_costs (id, provider, model, tokens_in, tokens_out, cost, latency_ms, quality_score, escalation, turn_id, cached, created_at)
			 VALUES (?, 'openrouter', 'openrouter/gpt-4', 10, 20, 0.01, 900, ?, 0, ?, 0, datetime('now'))`,
			fmt.Sprintf("cost-%d", i), 0.4+float64(i)*0.1, fmt.Sprintf("turn-%d", i))
		if err != nil {
			t.Fatalf("insert inference_cost %d: %v", i, err)
		}
	}

	qt := NewQualityTracker(50)
	qt.SeedFromHistory(ctx, store)

	if qt.ObservationCount("gpt-4") != 5 {
		t.Errorf("expected 5 observations, got %d", qt.ObservationCount("gpt-4"))
	}

	quality := qt.EstimatedQuality("gpt-4")
	if quality < 0.55 || quality > 0.65 {
		t.Errorf("quality = %f, want around 0.6", quality)
	}
}

func TestIntentQualityTracker_SeedFromExerciseResults_WithStore(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		_, err := store.ExecContext(ctx,
			`INSERT INTO exercise_results (id, run_id, model, intent_class, complexity, prompt, content, quality, latency_ms, passed, error_msg, created_at)
			 VALUES (?, 'run-tool', 'openrouter/openai/gpt-4o-mini', 'TOOL_USE', 'simple', 'prompt', 'content', ?, 900, 1, NULL, datetime('now'))`,
			fmt.Sprintf("exercise-%d", i), 0.7+float64(i)*0.05)
		if err != nil {
			t.Fatalf("insert exercise_result %d: %v", i, err)
		}
	}

	iq := NewIntentQualityTracker(50)
	iq.SeedFromExerciseResults(ctx, store)

	if got := iq.ObservationCountForIntent("openai/gpt-4o-mini", "TOOL_USE"); got != 3 {
		t.Fatalf("canonical tool-use observations = %d, want 3", got)
	}
	quality := iq.EstimatedQualityForIntent("openai/gpt-4o-mini", "TOOL_USE")
	if quality < 0.74 || quality > 0.81 {
		t.Fatalf("quality = %f, want around 0.75", quality)
	}
}

func TestIntentQualityTracker_SeedFromExerciseResults_ResolvesLocalAliasKeys(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		_, err := store.ExecContext(ctx,
			`INSERT INTO exercise_results (id, run_id, model, intent_class, complexity, prompt, content, quality, latency_ms, passed, error_msg, created_at)
			 VALUES (?, 'run-local-tool', 'ollama/gemma4', 'TOOL_USE', 'simple', 'prompt', 'content', ?, 900, 1, NULL, datetime('now'))`,
			fmt.Sprintf("exercise-local-%d", i), 0.65+float64(i)*0.1)
		if err != nil {
			t.Fatalf("insert local exercise_result %d: %v", i, err)
		}
	}

	iq := NewIntentQualityTracker(50)
	iq.SeedFromExerciseResults(ctx, store)

	if got := iq.ObservationCountForIntentTarget("ollama", "gemma4", "TOOL_USE"); got != 2 {
		t.Fatalf("local alias observation count = %d, want 2", got)
	}
	quality := iq.EstimatedQualityForIntentTarget("ollama", "gemma4", "TOOL_USE")
	if quality < 0.69 || quality > 0.76 {
		t.Fatalf("local alias quality = %f, want around 0.70", quality)
	}
}

func TestIntentQualityTracker_SeedFromExerciseScorecardExcludesValidityOnlyFailures(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO exercise_results (id, run_id, model, intent_class, complexity, prompt, content, quality, latency_ms, passed, result_class, error_msg, created_at)
		 VALUES
		   ('exercise-valid', 'run-valid', 'ollama/qwen32b-tq', 'TOOL_USE', 'simple', 'prompt', 'content', 0.82, 900, 1, 'clean_pass', NULL, datetime('now', '-1 minute')),
		   ('exercise-invalid', 'run-invalid', 'ollama/qwen32b-tq', 'TOOL_USE', 'simple', 'prompt', '', 0.00, 12, 0, 'transport_error', 'API error: internal error', datetime('now'))`,
	); err != nil {
		t.Fatalf("insert exercise results: %v", err)
	}

	iq := NewIntentQualityTracker(50)
	iq.SeedFromExerciseResults(ctx, store)

	if got := iq.ObservationCountForIntentTarget("ollama", "qwen32b-tq", "TOOL_USE"); got != 1 {
		t.Fatalf("observations = %d, want 1 valid scorecard row", got)
	}
	if quality := iq.EstimatedQualityForIntentTarget("ollama", "qwen32b-tq", "TOOL_USE"); quality < 0.81 || quality > 0.83 {
		t.Fatalf("quality = %f, want valid row quality", quality)
	}
}

func TestLatencyTracker_SeedFromExerciseScorecard(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO exercise_results (id, run_id, model, intent_class, complexity, prompt, content, quality, latency_ms, phase_timings_json, passed, result_class, error_msg, created_at)
		 VALUES
		   ('exercise-latency-1', 'run-latency', 'ollama/phi4-mini:latest', 'CONVERSATION', 'simple', 'prompt', 'content', 0.62, 300000, '{"model_inference_ms":240000}', 1, 'clean_pass', NULL, datetime('now')),
		   ('exercise-latency-invalid', 'run-invalid', 'ollama/phi4-mini:latest', 'CONVERSATION', 'simple', 'prompt', '', 0.00, 12, '{"model_inference_ms":12}', 0, 'transport_error', 'API error: internal error', datetime('now', '+1 second'))`,
	); err != nil {
		t.Fatalf("insert exercise results: %v", err)
	}

	lt := NewLatencyTracker(50)
	lt.SeedFromExerciseResults(ctx, store)

	if got := lt.ObservationCount("ollama/phi4-mini:latest"); got != 1 {
		t.Fatalf("latency observations = %d, want 1 valid scorecard row", got)
	}
	if median := lt.MedianLatency("ollama/phi4-mini:latest"); median != 240000 {
		t.Fatalf("median latency = %d, want model-attributable scorecard latency", median)
	}
	if got := lt.ObservationCountForTarget("ollama", "phi4-mini:latest"); got != 1 {
		t.Fatalf("target latency observations = %d, want provider-qualified scorecard row", got)
	}
	if median := lt.MedianLatencyForTarget("ollama", "phi4-mini:latest"); median != 240000 {
		t.Fatalf("target median latency = %d, want provider-qualified scorecard latency", median)
	}
}

// ---------------------------------------------------------------------------
// Service.Complete full pipeline with store (covers recordCost async path)
// ---------------------------------------------------------------------------

func TestService_Complete_WithStore(t *testing.T) {
	store := tempStore(t)
	mock := &mockHTTP{
		statusCode: 200,
		body: `{
			"id": "store-test",
			"model": "gpt-4",
			"choices": [{"message": {"content": "response with store"}, "finish_reason": "stop"}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 20}
		}`,
	}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "store-p", URL: "http://mock", Format: FormatOpenAI,
		CostPerInputTok: 0.001, CostPerOutputTok: 0.002,
	}, mock)

	svc, _ := NewService(ServiceConfig{
		Primary: "store-p",
	}, store)
	svc.providers["store-p"] = client

	resp, err := svc.Complete(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "Explain how completion responses persist to the L2 store"}},
	})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if resp.Content != "response with store" {
		t.Errorf("content = %q", resp.Content)
	}

	// Poll until the async background worker has recorded the cost row.
	assert.Eventually(t, func() bool {
		var costCount int
		_ = store.QueryRowContext(context.Background(),
			`SELECT COUNT(*) FROM inference_costs`).Scan(&costCount)
		return costCount == 1
	}, 10*time.Second, 20*time.Millisecond, "expected 1 cost record")
}
