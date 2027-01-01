package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
)

// A reachable local embedder must be reported as semantic and run on the
// provider — the happy path BuildEmbedder must not degrade.
func TestBuildEmbedder_LocalReachableIsSemantic(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1,0.2]}]}`))
	}))
	defer ts.Close()

	cfg := &core.Config{
		Memory: core.MemoryConfig{EmbeddingProvider: "ollama"}, // explicit: turnkey providers are never auto-selected
		Providers: map[string]core.ProviderConfig{
			"ollama": {IsLocal: true, URL: ts.URL, Format: "openai", EmbeddingPath: "/api/embed", EmbeddingModel: "nomic-embed-text"},
		},
	}
	client, tier := BuildEmbedder(context.Background(), cfg, 2*time.Second)
	if tier.Mode != EmbedModeProvider {
		t.Fatalf("mode = %q (detail %q), want %q", tier.Mode, tier.Detail, EmbedModeProvider)
	}
	if tier.Provider != "ollama" || tier.Model != "nomic-embed-text" {
		t.Fatalf("provider/model = %q/%q, want ollama/nomic-embed-text", tier.Provider, tier.Model)
	}
	if client.Mode() != EmbedModeProvider {
		t.Fatalf("client mode = %q, want %q (tier and live client must agree)", client.Mode(), EmbedModeProvider)
	}
}

// An unreachable local embedder must fall back to n-gram AND report it, with a
// Detail explaining why. This is the whole point of the probe: never claim
// semantic strength the embedder cannot deliver.
func TestBuildEmbedder_LocalUnreachableFallsBackHonestly(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := ts.URL
	ts.Close() // connection now refused — a configured-but-unreachable local embedder

	cfg := &core.Config{
		Memory: core.MemoryConfig{EmbeddingProvider: "ollama"}, // explicit: turnkey providers are never auto-selected
		Providers: map[string]core.ProviderConfig{
			"ollama": {IsLocal: true, URL: deadURL, Format: "openai", EmbeddingPath: "/api/embed", EmbeddingModel: "nomic-embed-text"},
		},
	}
	client, tier := BuildEmbedder(context.Background(), cfg, time.Second)
	if tier.Mode != EmbedModeFallback {
		t.Fatalf("mode = %q, want %q", tier.Mode, EmbedModeFallback)
	}
	if tier.Detail == "" {
		t.Fatal("fallback tier must carry a Detail explaining the unreachability")
	}
	if !client.UsesFallback() {
		t.Fatal("client must run on the n-gram floor when the local embedder is unreachable")
	}
}

// A cloud embedder is trusted as configured and must NOT be probed at boot
// (no external call / key requirement). Pointing it at a dead URL must still
// yield a semantic tier, proving the probe was skipped.
func TestBuildEmbedder_CloudNotProbed(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := ts.URL
	ts.Close()

	cfg := &core.Config{
		Memory: core.MemoryConfig{EmbeddingProvider: "openai"}, // explicit: cloud is a turnkey option, never auto-selected
		Providers: map[string]core.ProviderConfig{
			"openai": {IsLocal: false, URL: deadURL, Format: "openai", EmbeddingPath: "/v1/embeddings", EmbeddingModel: "text-embedding-3-small"},
		},
	}
	_, tier := BuildEmbedder(context.Background(), cfg, time.Second)
	if tier.Mode != EmbedModeProvider || tier.Provider != "openai" {
		t.Fatalf("cloud embedder should report semantic without probing: got %+v", tier)
	}
}

// No embedder configured selects the bundled sidecar (the standing default). When
// that sidecar is not running, the tier must degrade to the honest n-gram floor.
// The port is pinned to a free one so the result does not depend on whether a real
// sidecar happens to hold DefaultSidecarPort on the host running the test.
func TestBuildEmbedder_NoProviderIsFallback(t *testing.T) {
	t.Setenv(EnvEmbedderPort, strconv.Itoa(freeLoopbackPort(t)))

	client, tier := BuildEmbedder(context.Background(), &core.Config{}, time.Second)
	if tier.Mode != EmbedModeFallback || !client.UsesFallback() {
		t.Fatalf("empty config should yield n-gram fallback: tier=%+v fallback=%v", tier, client.UsesFallback())
	}
}

// Probe surfaces provider errors instead of masking them as Embed does.
func TestProbe_SurfacesErrors(t *testing.T) {
	// No provider: explicit error rather than a silent n-gram success.
	if err := NewEmbeddingClient(nil).Probe(context.Background()); err == nil {
		t.Fatal("Probe on a fallback client should error, not mask")
	}

	// Provider returning non-200 must be reported as an error.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no model", http.StatusNotFound)
	}))
	defer ts.Close()
	ec := NewEmbeddingClient(&Provider{URL: ts.URL, Format: FormatOpenAI, EmbeddingPath: "/api/embed", EmbeddingModel: "nomic-embed-text"})
	err := ec.Probe(context.Background())
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("Probe should surface the non-200 status, got %v", err)
	}
}
