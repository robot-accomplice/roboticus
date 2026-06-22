package llm

import (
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
	byName := map[string]Provider{}
	for _, p := range provs {
		byName[p.Name] = p
	}
	if !byName["ollama"].IsLocal || byName["openai"].IsLocal {
		t.Errorf("IsLocal mapping wrong: %+v", byName)
	}
	// The bundled local chat host is now ALWAYS registered (so it can be activated at
	// runtime without a daemon restart) — a candidate provider and the LAST-resort
	// fallback even when disabled. The sidecar's running state + the breaker gate
	// usability; appended last, it's only tried when every configured route is exhausted.
	if _, ok := byName[SidecarChatProviderName]; !ok {
		t.Errorf("bundled chat host should always be registered as a candidate, got %v", byName)
	}
	if len(provs) != 3 {
		t.Fatalf("want 3 providers (openai, ollama, bundled-chat), got %d", len(provs))
	}
	if len(fb) != 2 || fb[0] != "ollama/llama3.2" {
		t.Fatalf("configured fallbacks should pass through first, got %v", fb)
	}
	if fb[len(fb)-1] != SidecarChatRoutingSpec() {
		t.Errorf("bundled chat host should be appended as the LAST-resort fallback, got %v", fb)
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
		if f == SidecarChatRoutingSpec() {
			found = true
		}
	}
	if !found {
		t.Errorf("enabled chat host should append its routing spec to fallbacks, got %v", fb)
	}
}

func TestProvidersFromConfig_NilConfig(t *testing.T) {
	if p, f := ProvidersFromConfig(nil); p != nil || f != nil {
		t.Errorf("nil config should yield nil, got %v / %v", p, f)
	}
}
