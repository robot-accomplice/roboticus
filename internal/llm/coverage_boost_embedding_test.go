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
// Quality: SeedFromHistory (quality.go:109 — 0%)
// ---------------------------------------------------------------------------

func TestQualityTracker_SeedFromHistory_NilStore(t *testing.T) {
	qt := NewQualityTracker(50)
	// Should not panic with nil store.
	qt.SeedFromHistory(context.Background(), nil)
	if qt.ObservationCount("anything") != 0 {
		t.Error("should have 0 observations after nil store seed")
	}
}

// TestQualityFromResponse_Extended supplements the existing test in quality_test.go.
func TestQualityFromResponse_Extended(t *testing.T) {
	// Test content-length fallback with large content.
	resp := &Response{Content: strings.Repeat("x", 400), Usage: Usage{OutputTokens: 0}}
	got := qualityFromResponse(resp)
	if got < 0.55 || got > 0.65 {
		t.Errorf("qualityFromResponse (content fallback) = %f", got)
	}
}

// ---------------------------------------------------------------------------
// Embedding: embedOpenAI, embedGoogle, setAuth (embedding.go — 0%)
// ---------------------------------------------------------------------------

func TestEmbeddingClient_EmbedOpenAI(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{
			"data": [
				{"embedding": [0.1, 0.2, 0.3]},
				{"embedding": [0.4, 0.5, 0.6]}
			]
		}`)
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		Name:           "test-openai-embed",
		URL:            ts.URL,
		Format:         FormatOpenAI,
		EmbeddingPath:  "/v1/embeddings",
		EmbeddingModel: "text-embedding-3-small",
	})

	results, err := ec.Embed(context.Background(), []string{"hello", "world"}, TaskClustering)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 embeddings, got %d", len(results))
	}
	if results[0][0] != 0.1 || results[1][2] != 0.6 {
		t.Errorf("unexpected embedding values: %v", results)
	}
}

func TestEmbeddingClient_EmbedOpenAI_ServerError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		URL: ts.URL, Format: FormatOpenAI,
		EmbeddingPath: "/v1/embeddings", EmbeddingModel: "m",
	})
	results, err := ec.Embed(context.Background(), []string{"test"}, TaskClustering)
	if err != nil {
		t.Fatalf("should fallback, not error: %v", err)
	}
	// Should have fallen back to n-gram.
	if len(results) != 1 || len(results[0]) != ngramDim {
		t.Errorf("expected fallback n-gram with dim=%d, got len=%d", ngramDim, len(results[0]))
	}
}

func TestEmbeddingClient_EmbedGoogle(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "batchEmbedContents") {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{
			"embeddings": [
				{"values": [0.7, 0.8, 0.9]}
			]
		}`)
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		Name:           "test-google-embed",
		URL:            ts.URL,
		Format:         FormatGoogle,
		EmbeddingPath:  "/v1/embeddings",
		EmbeddingModel: "text-embedding-004",
	})

	results, err := ec.embedGoogle(context.Background(), ec.provider.Load(), []string{"test"})
	if err != nil {
		t.Fatalf("embedGoogle: %v", err)
	}
	if len(results) != 1 || results[0][0] != 0.7 {
		t.Errorf("unexpected google embedding: %v", results)
	}
}

func TestEmbeddingClient_EmbedGoogle_ServerError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
	}))
	defer ts.Close()

	ec := testEmbeddingClient(ts.Client(), &Provider{
		URL: ts.URL, Format: FormatGoogle,
		EmbeddingPath: "/v1/embeddings", EmbeddingModel: "m",
	})
	results, err := ec.embedGoogle(context.Background(), ec.provider.Load(), []string{"test"})
	if err != nil {
		t.Fatalf("should fallback: %v", err)
	}
	if len(results) != 1 || len(results[0]) != ngramDim {
		t.Errorf("expected n-gram fallback")
	}
}

func TestEmbeddingClient_SetAuth(t *testing.T) {
	// With nil provider.
	ec := NewEmbeddingClient(nil)
	req, _ := http.NewRequest("GET", "http://test", nil)
	ec.setAuth(req, ec.provider.Load()) // should not panic

	// With bearer default via keystore.
	origResolver := KeyResolver
	defer func() { KeyResolver = origResolver }()
	KeyResolver = func(key string) string {
		if key == "test-embed_api_key" {
			return "testkey123"
		}
		return ""
	}
	ec = NewEmbeddingClient(&Provider{
		Name:         "test-embed",
		ExtraHeaders: map[string]string{"X-Custom": "val"},
	})

	req, _ = http.NewRequest("GET", "http://test", nil)
	ec.setAuth(req, ec.provider.Load())
	if req.Header.Get("Authorization") != "Bearer testkey123" {
		t.Errorf("auth = %s", req.Header.Get("Authorization"))
	}
	if req.Header.Get("X-Custom") != "val" {
		t.Errorf("extra header missing")
	}

	// With custom auth header.
	ec = NewEmbeddingClient(&Provider{
		Name:       "test-embed",
		AuthHeader: "x-api-key",
	})
	req, _ = http.NewRequest("GET", "http://test", nil)
	ec.setAuth(req, ec.provider.Load())
	if req.Header.Get("x-api-key") != "testkey123" {
		t.Errorf("custom auth = %s", req.Header.Get("x-api-key"))
	}
}

func TestEmbeddingClient_SetAuth_NoKey(t *testing.T) {
	ec := NewEmbeddingClient(&Provider{Name: "test-embed"})
	req, _ := http.NewRequest("GET", "http://test", nil)
	ec.setAuth(req, ec.provider.Load())
	if req.Header.Get("Authorization") != "" {
		t.Error("should not set auth with empty key")
	}
}

// ---------------------------------------------------------------------------
// Embedding: Embed dispatch for Anthropic fallback and default (embedding.go:39)
// ---------------------------------------------------------------------------

func TestEmbeddingClient_Embed_AnthropicFallback(t *testing.T) {
	ec := NewEmbeddingClient(&Provider{
		Format:        FormatAnthropic,
		EmbeddingPath: "/v1/embeddings",
	})
	results, err := ec.Embed(context.Background(), []string{"test"}, TaskClustering)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || len(results[0]) != ngramDim {
		t.Error("Anthropic should fall back to ngram")
	}
}

func TestEmbeddingClient_Embed_NilProvider(t *testing.T) {
	ec := NewEmbeddingClient(nil)
	results, err := ec.Embed(context.Background(), []string{"test"}, TaskClustering)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Error("nil provider should use ngram fallback")
	}
}
