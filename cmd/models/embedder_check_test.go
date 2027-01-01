package models

import (
	"testing"

	"roboticus/internal/llm"
)

func TestEmbedderCheckRuntimePinSkipsOnlyBundledSidecar(t *testing.T) {
	cases := []struct {
		name string
		tier llm.EmbeddingTier
		want bool
	}{
		{
			name: "operator-owned ollama embedder keeps runtime drift gate",
			tier: llm.EmbeddingTier{
				Mode:     llm.EmbedModeProvider,
				Provider: "ollama",
				URL:      "http://127.0.0.1:11434",
				IsLocal:  true,
			},
			want: true,
		},
		{
			name: "operator-owned alternate local embedder keeps fail-loud pin semantics",
			tier: llm.EmbeddingTier{
				Mode:     llm.EmbedModeProvider,
				Provider: "local-nomic",
				URL:      "http://127.0.0.1:11434",
				IsLocal:  true,
			},
			want: true,
		},
		{
			name: "bundled sidecar is pinned by gguf hash not ollama version api",
			tier: llm.EmbeddingTier{
				Mode:     llm.EmbedModeProvider,
				Provider: llm.BundledEmbedderProviderName,
				URL:      "http://127.0.0.1:11435",
				IsLocal:  true,
			},
			want: false,
		},
		{
			name: "cloud embedder is not runtime-probed",
			tier: llm.EmbeddingTier{
				Mode:     llm.EmbedModeProvider,
				Provider: "openai",
				URL:      "https://api.openai.com",
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := embedderCheckRequiresRuntimeVersionProbe("0.30.6", tc.tier)
			if got != tc.want {
				t.Fatalf("embedderCheckRequiresRuntimeVersionProbe() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEmbedderCheckRuntimePinSkipsEmptyPin(t *testing.T) {
	tier := llm.EmbeddingTier{
		Mode:     llm.EmbedModeProvider,
		Provider: "ollama",
		URL:      "http://127.0.0.1:11434",
		IsLocal:  true,
	}
	if embedderCheckRequiresRuntimeVersionProbe("", tier) {
		t.Fatal("empty expected_embedder_runtime must disable the Ollama runtime probe")
	}
}
