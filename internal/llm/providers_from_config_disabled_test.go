package llm

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

// TestProvidersFromConfig_DisabledProvidersAreAuthoritative pins F12: a provider
// in disabled_bundled_providers must be dropped from BOTH the routing candidates
// and the fallback chain, regardless of how its config block got there — so it
// stops appearing as a routing candidate and (since /api/health derives from the
// registered providers) stops appearing in health. The provider's config block
// stays in cfg.Providers, so disabling is re-enableable. Recorded defect: 15
// cloud providers in the disabled list still showed in /api/health after restart.
func TestProvidersFromConfig_DisabledProvidersAreAuthoritative(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Providers = map[string]core.ProviderConfig{
		"openai":   {URL: "https://api.openai.com", Format: "openai"},
		"deepseek": {URL: "https://api.deepseek.com", Format: "openai"},
	}
	cfg.Models.Primary = "openai/gpt-4o"
	cfg.Models.Fallback = []string{"openai/gpt-4o-mini", "deepseek/deepseek-v4-pro"}
	cfg.DisabledBundledProviders = []string{"DeepSeek"} // case-insensitive

	provs, fb := ProvidersFromConfig(&cfg)

	for _, p := range provs {
		if strings.EqualFold(p.Name, "deepseek") {
			t.Fatalf("disabled provider must not be a routing candidate, got %+v", provs)
		}
	}
	for _, f := range fb {
		if strings.HasPrefix(strings.ToLower(f), "deepseek/") {
			t.Fatalf("disabled provider must be dropped from the fallback chain, got %v", fb)
		}
	}

	// The enabled provider survives in both, and the config block is preserved for
	// the management UI (re-enableable).
	var hasOpenAIRoute, hasOpenAIFallback bool
	for _, p := range provs {
		if p.Name == "openai" {
			hasOpenAIRoute = true
		}
	}
	for _, f := range fb {
		if strings.HasPrefix(f, "openai/") {
			hasOpenAIFallback = true
		}
	}
	if !hasOpenAIRoute || !hasOpenAIFallback {
		t.Fatalf("enabled provider must remain in routes (%v) and fallbacks (%v)", provs, fb)
	}
	if _, kept := cfg.Providers["deepseek"]; !kept {
		t.Fatal("disabled provider's config block must be preserved for re-enable")
	}
}
