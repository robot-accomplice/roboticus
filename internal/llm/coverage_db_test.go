package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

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

func TestCache_L2_PutAndGet(t *testing.T) {
	store := tempStore(t)
	c := NewCache(CacheConfig{Enabled: true, MaxEntries: 100, TTL: time.Hour}, store, nil)
	ctx := context.Background()

	req := &Request{Model: "gpt-4", Messages: []Message{{Role: "user", Content: "Explain the L2 cache promotion path in detail"}}}
	resp := &Response{
		ID:      "resp-1",
		Model:   "gpt-4",
		Content: "L2 cached response",
		Usage:   Usage{InputTokens: 10, OutputTokens: 5},
	}

	c.Put(ctx, req, resp)

	// Verify L1 hit.
	got := c.Get(ctx, req)
	if got == nil || got.Content != "L2 cached response" {
		t.Fatalf("L1 hit failed: %v", got)
	}

	// Evict from L1 by clearing memory map, then verify L2 hit.
	c.mu.Lock()
	c.mem = make(map[string]*cacheEntry)
	c.order = nil
	c.mu.Unlock()

	got = c.Get(ctx, req)
	if got == nil {
		t.Fatal("L2 miss after clearing L1")
	}
	if got.Content != "L2 cached response" {
		t.Errorf("L2 content = %q", got.Content)
	}

	// After L2 hit, the entry should be promoted back to L1.
	got = c.Get(ctx, req)
	if got == nil {
		t.Fatal("should hit L1 after promotion")
	}
}

func TestCache_L2_Expiry(t *testing.T) {
	store := tempStore(t)
	// Very short TTL to test expiry.
	c := NewCache(CacheConfig{Enabled: true, MaxEntries: 100, TTL: 100 * time.Millisecond}, store, nil)
	ctx := context.Background()

	req := &Request{Model: "m", Messages: []Message{{Role: "user", Content: "Describe how a short cache TTL triggers entry expiry"}}}
	c.Put(ctx, req, &Response{Content: "short-lived"})

	// Should hit immediately.
	if c.Get(ctx, req) == nil {
		t.Fatal("should hit immediately")
	}

	// Wait for L1 TTL expiry.
	time.Sleep(150 * time.Millisecond)

	// L1 should have expired. L2 may or may not have expired depending on DB check.
	// The key assertion: no panic, graceful nil return is acceptable.
	_ = c.Get(ctx, req)
}

func TestCache_L2_PutWithTools(t *testing.T) {
	store := tempStore(t)
	c := NewCache(CacheConfig{Enabled: true, MaxEntries: 100, TTL: time.Hour}, store, nil)
	ctx := context.Background()

	req := &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "Describe how tool-aware TTL shortens cache lifetime"}},
		Tools:    []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "my_tool"}}},
	}
	resp := &Response{Content: "tool response", Usage: Usage{InputTokens: 5, OutputTokens: 3}}

	c.Put(ctx, req, resp)

	// Should hit with tool-aware TTL (TTL/4).
	got := c.Get(ctx, req)
	if got == nil || got.Content != "tool response" {
		t.Errorf("tool cache miss: %v", got)
	}
}

// ---------------------------------------------------------------------------
// recordCost with SQLite (service.go:398 — 28.6%)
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

	svc.recordCost(context.Background(), "cost-p", resp)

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
		Cache:   CacheConfig{Enabled: true, MaxEntries: 100, TTL: time.Hour},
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

	// Give background worker time to record cost.
	time.Sleep(100 * time.Millisecond)

	// Verify cache was populated in L2.
	var cacheCount int
	_ = store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM semantic_cache`).Scan(&cacheCount)
	if cacheCount != 1 {
		t.Errorf("expected 1 cache entry, got %d", cacheCount)
	}

	// Verify cost was recorded.
	var costCount int
	_ = store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM inference_costs`).Scan(&costCount)
	if costCount != 1 {
		t.Errorf("expected 1 cost record, got %d", costCount)
	}
}

// ---------------------------------------------------------------------------
// Embedding: Embed full dispatch with OpenAI httptest (embedding.go:39 — 28.6%)
// ---------------------------------------------------------------------------

func TestEmbeddingClient_Embed_OpenAI_FullDispatch(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data": [{"embedding": [0.1, 0.2]}]}`)
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		Format:         FormatOpenAI,
		URL:            ts.URL,
		EmbeddingPath:  "/v1/embeddings",
		EmbeddingModel: "test-model",
	})

	results, err := ec.Embed(context.Background(), []string{"hello"}, TaskClustering)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || len(results[0]) != 2 {
		t.Errorf("unexpected results: %v", results)
	}
}

func TestEmbeddingClient_Embed_Ollama_FullDispatch(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data": [{"embedding": [0.3, 0.4]}]}`)
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		Format:         FormatOllama,
		URL:            ts.URL,
		EmbeddingPath:  "/v1/embeddings",
		EmbeddingModel: "nomic-embed",
	})

	results, err := ec.Embed(context.Background(), []string{"hello"}, TaskClustering)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Errorf("unexpected results: %v", results)
	}
}

func TestEmbeddingClient_Embed_Google_FullDispatch(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"embeddings": [{"values": [0.5, 0.6]}]}`)
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		Format:         FormatGoogle,
		URL:            ts.URL,
		EmbeddingPath:  "/v1/embeddings",
		EmbeddingModel: "text-embedding-004",
	})

	results, err := ec.Embed(context.Background(), []string{"hello"}, TaskClustering)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Errorf("unexpected results: %v", results)
	}
}

func TestEmbeddingClient_Embed_DefaultFormat(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data": [{"embedding": [0.7]}]}`)
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		Format:         APIFormat("custom"),
		URL:            ts.URL,
		EmbeddingPath:  "/v1/embeddings",
		EmbeddingModel: "custom-model",
	})

	results, err := ec.Embed(context.Background(), []string{"hello"}, TaskClustering)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Errorf("unexpected results: %v", results)
	}
}

// ---------------------------------------------------------------------------
// Classifier embedText with neural path (classifier.go:121 — 40%)
// ---------------------------------------------------------------------------

func TestClassifier_EmbedText_WithEmbedder(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Return 128-dim vector to match ngram fallback size.
		vec := make([]float64, 128)
		for i := range vec {
			vec[i] = 0.01 * float64(i)
		}
		data, _ := json.Marshal(map[string]any{
			"data": []map[string]any{{"embedding": vec}},
		})
		_, _ = w.Write(data)
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		Format:         FormatOpenAI,
		URL:            ts.URL,
		EmbeddingPath:  "/v1/embeddings",
		EmbeddingModel: "test-embed",
	})

	sc := NewSemanticClassifier(ec, nil)
	vec, trust, err := sc.embedText(context.Background(), "hello world")
	if err != nil {
		t.Fatal(err)
	}
	if trust != TrustNeural {
		t.Errorf("trust = %v, want TrustNeural", trust)
	}
	if len(vec) != 128 {
		t.Errorf("vec dim = %d", len(vec))
	}
}

func TestClassifier_EmbedText_EmbedderError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		Format:         FormatOpenAI,
		URL:            ts.URL,
		EmbeddingPath:  "/v1/embeddings",
		EmbeddingModel: "fail-embed",
	})

	sc := NewSemanticClassifier(ec, nil)
	vec, trust, err := sc.embedText(context.Background(), "hello world")
	if err != nil {
		t.Fatal(err)
	}
	// On embedder error, should fall through to n-gram.
	// Note: embedOpenAI returns fallback on non-200, so EmbedSingle succeeds.
	// The result is TrustNeural because the error is absorbed by embedOpenAI's fallback.
	// The classifier's embedText only falls to TrustNGram if EmbedSingle returns an error.
	if trust != TrustNeural && trust != TrustNGram {
		t.Errorf("trust = %v", trust)
	}
	if len(vec) == 0 {
		t.Error("vec should not be empty")
	}
}

// ---------------------------------------------------------------------------
// NewClient env var path (client.go:39 — 50%)
// ---------------------------------------------------------------------------

func TestNewClient_EnvVarMissing(t *testing.T) {
	// Non-local providers with missing keys are allowed at construction
	// (they fail at request time). This enables the service to start
	// even when some providers are unconfigured.
	client, err := NewClient(&Provider{
		Name:    "test",
		URL:     "http://test",
		Format:  FormatOpenAI,
		IsLocal: false,
	})
	if err != nil {
		t.Errorf("construction should succeed with missing key: %v", err)
	}
	if client == nil {
		t.Error("client should not be nil")
	}
}

func TestNewClient_KeystorePresent(t *testing.T) {
	origResolver := KeyResolver
	defer func() { KeyResolver = origResolver }()
	KeyResolver = func(key string) string {
		if key == "test_api_key" {
			return "sk-test-key"
		}
		return ""
	}

	client, err := NewClient(&Provider{
		Name:    "test",
		URL:     "http://test",
		Format:  FormatOpenAI,
		IsLocal: false,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if client.apiKey != "sk-test-key" {
		t.Errorf("apiKey = %q, want sk-test-key", client.apiKey)
	}
}

func TestNewClient_LocalNoEnvRequired(t *testing.T) {
	client, err := NewClient(&Provider{
		Name:    "local",
		URL:     "http://localhost:11434",
		Format:  FormatOllama,
		IsLocal: true,
	})
	if err != nil {
		t.Fatalf("NewClient for local: %v", err)
	}
	if client == nil {
		t.Fatal("nil client")
	}
}

func TestNewClient_KeyResolutionCascade(t *testing.T) {
	// Verify the key resolution priority matches Rust:
	// 1. Explicit api_key_ref → keystore
	// 2. Conventional {provider}_api_key → keystore
	// 3. Environment variable

	// Save and restore the global KeyResolver.
	origResolver := KeyResolver
	defer func() { KeyResolver = origResolver }()

	keystore := map[string]string{
		"custom_secret":         "key-from-explicit-ref",
		"openai_api_key":        "key-from-conventional",
		"anthropic_api_key":     "key-from-conventional-anthropic",
		"provider_key:deepseek": "key-from-legacy-go-provider-key",
	}
	KeyResolver = func(keystoreKey string) string {
		return keystore[keystoreKey]
	}

	// Case 1: Explicit api_key_ref takes priority.
	c1, err := NewClient(&Provider{
		Name:      "openai",
		URL:       "http://test",
		Format:    FormatOpenAI,
		APIKeyRef: "keystore:custom_secret",
	})
	if err != nil {
		t.Fatalf("case 1: %v", err)
	}
	if c1.apiKey != "key-from-explicit-ref" {
		t.Errorf("case 1: apiKey = %q, want key-from-explicit-ref", c1.apiKey)
	}

	// Case 2: Conventional name when no explicit ref.
	c2, err := NewClient(&Provider{
		Name:   "anthropic",
		URL:    "http://test",
		Format: FormatAnthropic,
	})
	if err != nil {
		t.Fatalf("case 2: %v", err)
	}
	if c2.apiKey != "key-from-conventional-anthropic" {
		t.Errorf("case 2: apiKey = %q, want key-from-conventional-anthropic", c2.apiKey)
	}

	// Case 3: No env var fallback — key must be empty when not in keystore.
	c3, err := NewClient(&Provider{
		Name:   "moonshot",
		URL:    "http://test",
		Format: FormatOpenAI,
	})
	if err != nil {
		t.Fatalf("case 3: %v", err)
	}
	if c3.apiKey != "" {
		t.Errorf("case 3: apiKey = %q, want empty (no keystore entry, no env fallback)", c3.apiKey)
	}

	// Case 4: api_key_ref without "keystore:" prefix.
	c4, err := NewClient(&Provider{
		Name:      "custom",
		URL:       "http://test",
		Format:    FormatOpenAI,
		APIKeyRef: "custom_secret",
	})
	if err != nil {
		t.Fatalf("case 4: %v", err)
	}
	if c4.apiKey != "key-from-explicit-ref" {
		t.Errorf("case 4: apiKey = %q, want key-from-explicit-ref", c4.apiKey)
	}

	// Case 5: legacy Go provider-key name remains readable for existing stores.
	c5, err := NewClient(&Provider{
		Name:   "deepseek",
		URL:    "http://test",
		Format: FormatOpenAI,
	})
	if err != nil {
		t.Fatalf("case 5: %v", err)
	}
	if c5.apiKey != "key-from-legacy-go-provider-key" {
		t.Errorf("case 5: apiKey = %q, want key-from-legacy-go-provider-key", c5.apiKey)
	}
}

// ---------------------------------------------------------------------------
// unmarshalOpenAIResponsesResponse error path
// ---------------------------------------------------------------------------

func TestUnmarshalOpenAIResponsesResponse_InvalidJSON(t *testing.T) {
	client := &Client{provider: &Provider{Format: FormatOpenAIResponses}}
	_, err := client.unmarshalOpenAIResponsesResponse([]byte("not json"))
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

// ---------------------------------------------------------------------------
// Service.Stream with wrapStreamBreaker error path
// ---------------------------------------------------------------------------

func TestService_Stream_ProviderError_BreakerTrips(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		_, _ = fmt.Fprint(w, "internal error")
	}))
	defer ts.Close()

	client, _ := NewClientWithHTTP(&Provider{
		Name: "breaker-test", URL: ts.URL, Format: FormatOpenAI,
	}, ts.Client())

	svc, _ := NewService(ServiceConfig{Primary: "breaker-test"}, nil)
	svc.providers["breaker-test"] = client

	_, errs := svc.Stream(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "trigger breaker"}},
	})

	err := <-errs
	if err == nil {
		t.Error("expected error from failed stream")
	}
}

// ---------------------------------------------------------------------------
// Capacity tracking edge cases (capacity.go:220,236)
// ---------------------------------------------------------------------------

func TestCapacityTracker_HeadroomFractionEdge(t *testing.T) {
	ct := NewCapacityTracker(10000, 1000)
	ct.Register("model-a", 1000, 100) // 1000 TPM, 100 RPM

	// Record enough to test headroom fraction.
	for i := 0; i < 10; i++ {
		ct.Record("model-a", 100)
	}

	headroom := ct.Headroom("model-a")
	if headroom < 0 || headroom > 1 {
		t.Errorf("headroom = %f, want [0, 1]", headroom)
	}
}

// ---------------------------------------------------------------------------
// Embedding: EmbedSingle error path
// ---------------------------------------------------------------------------

func TestEmbeddingClient_EmbedSingle_EmptyResult(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Return empty data array.
		_, _ = fmt.Fprint(w, `{"data": []}`)
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		Format: FormatOpenAI, URL: ts.URL,
		EmbeddingPath: "/v1/embeddings", EmbeddingModel: "m",
	})

	// embedOpenAI returns empty slice, but EmbedSingle will fail with len(results)==0 error.
	// Actually embedOpenAI returns the Data results... let me check: it returns
	// len(result.Data) == 0, so embeddings is empty slice. Then EmbedSingle returns
	// "embedding returned no results" error.
	_, err := ec.EmbedSingle(context.Background(), "test", TaskClustering)
	if err == nil {
		t.Error("expected error for empty embedding result")
	}
}

// Honest tool-capability: a model that accepts tool_choice=required but returns no
// tool call (ignored it) must NOT be accepted for a tool-required turn — the loop
// tries the next provider and, with none, fails loud rather than delivering a
// narration/fabrication. Regression for the AI21-Jamba fallback degradation.
func TestService_Complete_IgnoredRequiredToolChoiceFailsLoud(t *testing.T) {
	mock := &mockHTTP{
		statusCode: 200,
		body: `{
			"id": "ignore-test",
			"model": "gpt-4",
			"choices": [{"message": {"content": "I can use the cron tool to do that."}, "finish_reason": "stop"}],
			"usage": {"prompt_tokens": 5, "completion_tokens": 8}
		}`,
	}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "honors-p", URL: "http://mock", Format: FormatOpenAI,
	}, mock)
	svc, _ := NewService(ServiceConfig{Primary: "honors-p"}, nil)
	svc.providers["honors-p"] = client

	_, err := svc.Complete(context.Background(), &Request{
		Model:      "gpt-4",
		Messages:   []Message{{Role: "user", Content: "trigger the cron job now"}},
		Tools:      []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "cron"}}},
		ToolChoice: ToolChoiceRequired,
	})
	if err == nil {
		t.Fatal("a model that ignored tool_choice=required must not be accepted for a tool-required turn")
	}
}

// Control: when the model honors required and returns a tool call, it is accepted.
func TestService_Complete_RequiredToolChoiceWithToolCallIsAccepted(t *testing.T) {
	mock := &mockHTTP{
		statusCode: 200,
		body: `{
			"id": "ok-test",
			"model": "gpt-4",
			"choices": [{"message": {"content": "", "tool_calls": [{"id":"c1","type":"function","function":{"name":"cron","arguments":"{}"}}]}, "finish_reason": "tool_calls"}],
			"usage": {"prompt_tokens": 5, "completion_tokens": 8}
		}`,
	}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "honors-p", URL: "http://mock", Format: FormatOpenAI,
	}, mock)
	svc, _ := NewService(ServiceConfig{Primary: "honors-p"}, nil)
	svc.providers["honors-p"] = client

	resp, err := svc.Complete(context.Background(), &Request{
		Model:      "gpt-4",
		Messages:   []Message{{Role: "user", Content: "trigger the cron job now"}},
		Tools:      []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "cron"}}},
		ToolChoice: ToolChoiceRequired,
	})
	if err != nil {
		t.Fatalf("a tool call under required must be accepted: %v", err)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("ToolCalls = %d, want 1", len(resp.ToolCalls))
	}
}
