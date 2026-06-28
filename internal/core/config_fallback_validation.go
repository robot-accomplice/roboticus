package core

import (
	"strings"

	"github.com/rs/zerolog/log"
)

// keylessFallbackProviders returns the distinct providers referenced in
// models.fallbacks that are NON-LOCAL yet have NO configured credential (neither an
// api_key_ref nor an OAuth client). Such a provider cannot authenticate, so when the
// primary fails the chain silently skips it — leaving less resilience than the
// configured fallback list implies. Local providers need no key; unknown providers
// are left to other validation.
func keylessFallbackProviders(c *Config) []string {
	var out []string
	seen := map[string]bool{}
	for _, fb := range c.Models.Fallback {
		prov := fb
		if i := strings.Index(fb, "/"); i >= 0 {
			prov = fb[:i]
		}
		if prov == "" || seen[prov] {
			continue
		}
		p, ok := c.Providers[prov]
		if !ok {
			continue
		}
		if !p.IsLocal && p.APIKeyRef == "" && p.OAuthClientID == "" {
			out = append(out, prov)
			seen[prov] = true
		}
	}
	return out
}

// WarnKeylessFallbackProviders logs (advisory, not an error — the config is
// structurally valid, the fallback is just non-functional) each fallback provider
// with no credential configured. Mirrors WarnEmptyFilesystemAllowlistFailureOpen.
func WarnKeylessFallbackProviders(c *Config) {
	for _, prov := range keylessFallbackProviders(c) {
		log.Warn().Str("provider", prov).Msg("models.fallbacks references a provider with no API key or OAuth credential configured — it cannot authenticate, so the fallback chain silently skips it (weaker resilience than the configured fallbacks imply)")
	}
}
