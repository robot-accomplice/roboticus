package core

import "testing"

// TestBundledProviders_AD8CloudMenu verifies the v1.2.0 broadened cloud menu:
// the new providers parse, ride the openai adapter, and are capability-gated by
// which paths they declare (embedding pickers vs chat pickers).
func TestBundledProviders_AD8CloudMenu(t *testing.T) {
	providers := parseBundledProviders()

	embedders := []string{"voyage", "jina", "mistral", "together", "fireworks"}
	for _, name := range embedders {
		p, ok := providers[name]
		if !ok {
			t.Fatalf("embedding provider %q missing from registry", name)
		}
		if p.Format != "openai" {
			t.Errorf("%s format = %q, want openai", name, p.Format)
		}
		if p.EmbeddingPath == "" || p.EmbeddingModel == "" {
			t.Errorf("%s must declare an embedding endpoint+model (capability gate)", name)
		}
	}

	chatOnly := []string{"groq", "xai", "cerebras"}
	for _, name := range chatOnly {
		p, ok := providers[name]
		if !ok {
			t.Fatalf("chat provider %q missing from registry", name)
		}
		if p.ChatPath == "" {
			t.Errorf("%s must declare a chat endpoint", name)
		}
		if p.EmbeddingPath != "" {
			t.Errorf("%s has no embeddings endpoint; must not advertise one", name)
		}
	}
}

// TestBundledProviders_DeepSeekBalancePath verifies DeepSeek declares the
// balance endpoint that `provider balance` reads. Without it the command reports
// "balance not supported", so this is the capability gate for credit lookups.
func TestBundledProviders_DeepSeekBalancePath(t *testing.T) {
	providers := parseBundledProviders()
	p, ok := providers["deepseek"]
	if !ok {
		t.Fatal("deepseek missing from bundled registry")
	}
	if p.BalancePath != "/user/balance" {
		t.Errorf("deepseek balance_path = %q, want /user/balance", p.BalancePath)
	}
}
