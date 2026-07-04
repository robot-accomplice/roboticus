package llm

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// TestEnsureEmbeddingModel_BundledDoesNotHitConfigLookup pins the prod 2026-06-26 fix: when the
// embedding provider resolves to the reserved bundled embedder (a legacy / typo / reserved name
// routes there via SelectEmbeddingProvider), EnsureEmbeddingModel must provision the bundled GGUF
// directly, NOT look the reserved name up in cfg.Providers and fail with "is not defined in
// config". A cancelled context makes ProvisionGGUF fail fast with no real network pull and no
// writes, so the test only asserts the error is no longer the config-lookup error.
func TestEnsureEmbeddingModel_BundledDoesNotHitConfigLookup(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Memory.EmbeddingProvider = "llama-cpp" // legacy name -> routes to the bundled embedder
	if got := SelectEmbeddingProvider(&cfg); got != BundledEmbedderProviderName {
		t.Fatalf("setup: expected routing to %q, got %q", BundledEmbedderProviderName, got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // ProvisionGGUF fails fast on a cancelled ctx -- no network pull, no writes
	_, _, err := EnsureEmbeddingModel(ctx, &cfg, nil)
	if err != nil && strings.Contains(err.Error(), "is not defined in config") {
		t.Fatalf("regression: the bundled embedder hit the config-lookup error instead of the bundled provision path: %v", err)
	}
}
