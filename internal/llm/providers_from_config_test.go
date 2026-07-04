package llm

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

func TestProvidersFromConfig_MapsProvidersAndFallbacks(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Providers = map[string]core.ProviderConfig{
		"openai": {URL: "https://api.openai.com", Format: "openai"},
		"ollama": {URL: "http://localhost:11434", Format: "ollama", IsLocal: true},
	}
	cfg.Models.Primary = "gpt-4o"
	cfg.Models.Fallback = []string{"ollama/llama3.2"}

	provs, fb := ProvidersFromConfig(&cfg)
	if len(provs) != 2 {
		t.Fatalf("want 2 providers, got %d", len(provs))
	}
	byName := map[string]Provider{}
	for _, p := range provs {
		byName[p.Name] = p
	}
	if !byName["ollama"].IsLocal || byName["openai"].IsLocal {
		t.Errorf("IsLocal mapping wrong: %+v", byName)
	}
	// The shared mapping stays conditional (the mechanic workspace judge uses it, and must
	// not pick up a disabled local host). The router's ALWAYS-registered route for runtime
	// activation lives in buildLLMService, not here.
	if len(fb) != 1 || fb[0] != "ollama/llama3.2" {
		t.Errorf("fallbacks should pass through unchanged when chat host disabled, got %v", fb)
	}
}

func TestProvidersFromConfig_RegistersChatHostWhenEnabled(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Providers = map[string]core.ProviderConfig{"openai": {URL: "https://api.openai.com", Format: "openai"}}
	cfg.Models.LocalChatHost = core.LocalChatHostConfig{Enable: true} // backed by the bundled floor

	provs, fb := ProvidersFromConfig(&cfg)
	hasChatHost := false
	for _, p := range provs {
		if p.Name == SidecarChatProviderName {
			hasChatHost = true
		}
	}
	if !hasChatHost {
		t.Error("enabled chat host should be registered as a routing provider")
	}
	found := false
	for _, f := range fb {
		if IsBundledChatRoute(f) {
			found = true
			// #2: the bundled route must carry the REAL resolved model name, never the
			// "bundled-local" placeholder (IsBundledChatRoute keys on the provider prefix).
			if strings.Contains(f, "bundled-local") {
				t.Errorf("bundled route must name the real model, not the bundled-local placeholder: %q", f)
			}
		}
	}
	if !found {
		t.Errorf("enabled chat host should append its bundled routing spec to fallbacks, got %v", fb)
	}
}

func TestProvidersFromConfig_NilConfig(t *testing.T) {
	if p, f := ProvidersFromConfig(nil); p != nil || f != nil {
		t.Errorf("nil config should yield nil, got %v / %v", p, f)
	}
}
