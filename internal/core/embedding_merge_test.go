package core

import "testing"

// A provider declared in the main config with empty embedding fields (the shape
// struct-serialized settings always write) must NOT shadow the embedding
// endpoint from the bundled defaults. Before the backfill fix, the merge filled
// url/tier/format but not embedding_path/embedding_model, so the resolved ollama
// provider had no embedding config and the semantic embedder silently degraded
// to the n-gram floor on every real (settings-written) config. This test fails
// if that regression returns.
func TestMergeBundledProviders_BackfillsEmbeddingOntoShadowingEntry(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = map[string]ProviderConfig{
		"ollama": {
			URL:            "http://127.0.0.1:11434",
			Format:         "openai",
			IsLocal:        true,
			EmbeddingPath:  "", // empty — as written by struct serialization
			EmbeddingModel: "",
		},
	}

	cfg.MergeBundledProviders()

	got := cfg.Providers["ollama"]
	if got.EmbeddingPath == "" {
		t.Fatal("embedding_path was not backfilled from bundled defaults")
	}
	if got.EmbeddingModel != "nomic-embed-text" {
		t.Fatalf("embedding_model = %q, want nomic-embed-text", got.EmbeddingModel)
	}
	if got.EmbeddingDimensions == 0 {
		t.Fatal("embedding_dimensions was not backfilled from bundled defaults")
	}
	// A non-empty user value must still win over the bundled default.
	if got.URL != "http://127.0.0.1:11434" {
		t.Fatalf("user URL was overwritten: got %q", got.URL)
	}
}

// A user that explicitly sets a different embedding model must keep it — the
// backfill only fills empties, it does not override.
func TestMergeBundledProviders_DoesNotOverrideExplicitEmbedding(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = map[string]ProviderConfig{
		"ollama": {
			URL:            "http://127.0.0.1:11434",
			Format:         "openai",
			IsLocal:        true,
			EmbeddingPath:  "/custom/embed",
			EmbeddingModel: "mxbai-embed-large",
		},
	}

	cfg.MergeBundledProviders()

	got := cfg.Providers["ollama"]
	if got.EmbeddingModel != "mxbai-embed-large" || got.EmbeddingPath != "/custom/embed" {
		t.Fatalf("explicit embedding config was overwritten: path=%q model=%q", got.EmbeddingPath, got.EmbeddingModel)
	}
}
