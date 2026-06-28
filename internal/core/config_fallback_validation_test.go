package core

import "testing"

// keylessFallbackProviders flags a non-functional fallback chain: a cloud provider
// in models.fallbacks with no credential cannot authenticate, so the chain silently
// skips it — the user has less resilience than the config implies. WHY each case:
func TestKeylessFallbackProviders(t *testing.T) {
	c := &Config{
		Providers: map[string]ProviderConfig{
			"openrouter": {APIKeyRef: "OPENROUTER_KEY"}, // keyed cloud -> functional, not flagged
			"deepseek":   {},                            // cloud, no key, no oauth -> FLAGGED
			"oauthcloud": {OAuthClientID: "abc"},        // oauth credential -> functional, not flagged
			"bundled":    {IsLocal: true},               // local -> never needs a key
		},
	}
	c.Models.Fallback = []string{"openrouter/x", "deepseek/y", "oauthcloud/z", "bundled/local", "deepseek/dup", "unknownprov/m"}

	got := keylessFallbackProviders(c)
	// Only the non-local, credential-less provider — deduped; keyed/oauth/local
	// excluded; an unknown provider is left to other validation.
	if len(got) != 1 || got[0] != "deepseek" {
		t.Fatalf("want [deepseek], got %v", got)
	}
}
