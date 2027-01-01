package llm

import (
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

// TestEmbeddingResolution_BundledEngineNeverSelectsOllama locks the fix for the local-chat-host
// soak defect: a config selecting the bundled engine but no explicit embedding_provider must resolve
// to bundled-llama.cpp, never to the ollama turnkey provider that MergeBundledProviders injects.
//
// Reproduced-RED history (before the fix): SelectEmbeddingProvider ignored EffectiveEmbeddingEngine
// and, with embedding_provider empty, auto-selected the injected ollama (is_local + nomic-embed).
// The real trigger was the daemon's BOOT embedder resolve (BuildEmbedder -> resolveAndProbe, gated
// on SelectEmbeddingProvider == BundledEmbedderProviderName) and the sidecar OnUnavailable rebind --
// NOT the memory-curation heartbeat, which uses the daemon-bound embedder. Either boot path probed
// http://localhost:11434/api/embed and fell to n-gram, from a config that named no ollama.
func TestEmbeddingResolution_BundledEngineNeverSelectsOllama(t *testing.T) {
	load := func(t *testing.T, body string) core.Config {
		t.Helper()
		dir := t.TempDir()
		p := filepath.Join(dir, "roboticus.toml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := core.LoadEffectiveConfigFromFile(p)
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		return cfg
	}

	cases := []struct {
		name string
		toml string
	}{
		// The soak's exact [memory] (canonical value), naming no ollama.
		{"engine bundled-llama.cpp", "[agent]\nname=\"x\"\n\n[memory]\nembedding_engine = \"bundled-llama.cpp\"\n"},
		// Legacy bare token must still resolve to bundled (accepted on read, migrated by the mechanic).
		{"legacy engine bundled", "[agent]\nname=\"x\"\n\n[memory]\nembedding_engine = \"bundled\"\n"},
		// Standing default: nothing configured -> bundled, never a turnkey provider.
		{"nothing configured (standing default)", "[agent]\nname=\"x\"\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := load(t, c.toml)
			if _, injected := cfg.Providers["ollama"]; !injected {
				t.Fatal("precondition: MergeBundledProviders should inject ollama as a turnkey option")
			}
			if got := SelectEmbeddingProvider(&cfg); got != BundledEmbedderProviderName {
				t.Errorf("SelectEmbeddingProvider = %q, want %q (a turnkey provider must never be auto-selected)", got, BundledEmbedderProviderName)
			}
			if tier := ResolveEmbeddingTier(&cfg); tier.Provider == "ollama" {
				t.Errorf("ResolveEmbeddingTier selected ollama %+v; bundled engine must never probe :11434", tier)
			}
		})
	}

	// An EXPLICIT turnkey choice is honored -- supported, just never a default.
	t.Run("explicit embedding_provider=ollama is honored", func(t *testing.T) {
		cfg := load(t, "[agent]\nname=\"x\"\n\n[memory]\nembedding_provider = \"ollama\"\n")
		if got := SelectEmbeddingProvider(&cfg); got != "ollama" {
			t.Errorf("explicit ollama not honored: got %q", got)
		}
	})
}
