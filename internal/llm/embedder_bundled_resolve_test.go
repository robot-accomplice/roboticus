package llm

import (
	"context"
	"strconv"
	"testing"
	"time"

	"roboticus/internal/core"
)

// When the operator selects the bundled embedder explicitly
// (memory.embedding_provider = "bundled-embedder"), a reachable + validated
// bundled sidecar must resolve to the SEMANTIC tier, never silently to the
// n-gram floor. This makes the config value load-bearing at the resolver and is
// honest/diagnosable in logs + status (operator: "cleaner for diagnostics and
// more transparent to the user").
func TestBuildEmbedder_BundledSelectedReachableIsSemantic(t *testing.T) {
	near := make([]float64, nomicEmbedDim)
	near[0], near[1] = 0.9, 0.1
	port := validationServer(t, [][]float64{vec768(0, 1.0), near, vec768(1, 1.0)})
	t.Setenv(EnvEmbedderPort, strconv.Itoa(port))

	cfg := &core.Config{}
	cfg.Memory.EmbeddingProvider = BundledEmbedderProviderName

	_, tier := BuildEmbedder(context.Background(), cfg, 2*time.Second)
	if tier.Mode != EmbedModeProvider {
		t.Fatalf("reachable bundled embedder must be semantic, got mode %q (detail %q)", tier.Mode, tier.Detail)
	}
	if tier.Provider != BundledEmbedderProviderName {
		t.Fatalf("tier provider = %q, want %q", tier.Provider, BundledEmbedderProviderName)
	}
}

// A configured-but-broken bundled embedder must degrade HONESTLY to the n-gram
// floor with a diagnostic Detail — never bind a vector-poisoning sidecar (the
// same fail-closed gate the daemon uses before BindProvider).
func TestBuildEmbedder_BundledSelectedInvalidFallsBackHonestly(t *testing.T) {
	// 128-d vectors mimic the n-gram floor / a wrong model: must fail validation.
	small := func(i int) []float64 { v := make([]float64, 128); v[i] = 1; return v }
	port := validationServer(t, [][]float64{small(0), small(0), small(1)})
	t.Setenv(EnvEmbedderPort, strconv.Itoa(port))

	cfg := &core.Config{}
	cfg.Memory.EmbeddingProvider = BundledEmbedderProviderName

	_, tier := BuildEmbedder(context.Background(), cfg, 2*time.Second)
	if tier.Mode != EmbedModeFallback {
		t.Fatalf("broken bundled embedder must fall back, got mode %q", tier.Mode)
	}
	if tier.Detail == "" {
		t.Fatal("bundled fallback must carry a diagnostic Detail (transparency)")
	}
}
