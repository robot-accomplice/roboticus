package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestWithEmbedCache_DeduplicatesIdenticalTaskAndTextWithinTurn(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"embedding": []float32{0.5, 0.25, 0.125}},
			},
		})
	}))
	defer srv.Close()

	ec := testEmbeddingClient(srv.Client(), &Provider{
		Name:           "test-embed",
		Format:         FormatOpenAI,
		URL:            srv.URL,
		EmbeddingPath:  "/v1/embeddings",
		EmbeddingModel: "text-embedding-3-small",
	})

	ctx := WithEmbedCache(context.Background())

	v1, err := ec.EmbedSingle(ctx, "check my calendar", TaskClassification)
	if err != nil {
		t.Fatalf("first embed: %v", err)
	}
	v2, err := ec.EmbedSingle(ctx, "check my calendar", TaskClassification)
	if err != nil {
		t.Fatalf("second embed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 upstream RPC for identical (task, text), got %d", calls.Load())
	}
	// Mutating the returned slice must not corrupt the cached vector.
	v1[0] = 99
	v3, err := ec.EmbedSingle(ctx, "check my calendar", TaskClassification)
	if err != nil {
		t.Fatalf("third embed: %v", err)
	}
	if v3[0] != 0.5 || v2[0] != 0.5 {
		t.Fatalf("cached vector mutated: v2=%v v3=%v", v2, v3)
	}

	// A different task prefix for the same text must not collide in the cache.
	if _, err := ec.EmbedSingle(ctx, "check my calendar", TaskSearchQuery); err != nil {
		t.Fatalf("different task embed: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 upstream RPCs across distinct tasks, got %d", calls.Load())
	}
}
