package llm

import "testing"

// TestKeylessFallbackProviders pins the keyless-fallback warning: a fallback that
// references a non-local, non-x402 provider with no key in the keystore is dead
// (it fails auth and is skipped), and must be surfaced. Local and x402 providers
// need no key; keyed providers are fine; duplicates collapse. Mirrors NewClient's
// keystore-only resolution so there are no false positives.
func TestKeylessFallbackProviders(t *testing.T) {
	prev := KeyResolver
	defer func() { KeyResolver = prev }()
	KeyResolver = func(ref string) string {
		// Only openai has a key in the keystore.
		if ref == "openai_api_key" {
			return "sk-test"
		}
		return ""
	}

	providers := []Provider{
		{Name: "openai"},                      // keyed → not flagged
		{Name: "deepseek"},                    // non-local, no key → keyless
		{Name: "bundled-chat", IsLocal: true}, // local → not flagged
		{Name: "venice", X402Enabled: true},   // x402 → not flagged
	}
	fallbacks := []string{
		"deepseek/deepseek-v4-pro",
		"openai/gpt-4o-mini",
		"bundled-chat/bundled-local",
		"venice/anything",
		"deepseek/again", // duplicate provider — must collapse
		"unknown/model",  // unknown provider — ignored (different problem)
	}

	got := KeylessFallbackProviders(providers, fallbacks)
	if len(got) != 1 || got[0] != "deepseek" {
		t.Fatalf("KeylessFallbackProviders = %v, want [deepseek]", got)
	}
}
