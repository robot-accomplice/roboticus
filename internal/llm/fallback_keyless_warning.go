package llm

import (
	"strings"

	"roboticus/internal/core"
)

// providerHasResolvableKey reports whether a provider can authenticate: local and
// x402 providers need no API key, and a non-local provider needs one resolvable
// from the keystore. It mirrors NewClient's resolution cascade EXACTLY
// (keystore-only via KeyResolver, no env fallback) so the keyless warning never
// diverges from what the client will actually find at request time.
func providerHasResolvableKey(p *Provider) bool {
	if p == nil {
		return false
	}
	if p.IsLocal || p.X402Enabled {
		return true
	}
	if p.resolveKey == nil && !HasKeyResolver() {
		return false
	}
	resolve := keyResolverFor(p)
	for _, ref := range core.ProviderKeyLookupNames(p.Name, p.APIKeyRef) {
		if resolve(ref) != "" {
			return true
		}
	}
	return false
}

// KeylessFallbackProviders returns the distinct provider names in the fallback
// chain that have no resolvable API key — so the entry will fail auth at request
// time and be silently skipped. It exists to warn the operator that a configured
// fallback is effectively dead (e.g. a fresh local-first install whose default
// cloud fallbacks were never keyed). Unknown provider names are ignored here:
// that is a separate misconfiguration, not a keyless one.
func KeylessFallbackProviders(providers []Provider, fallbacks []string) []string {
	byName := make(map[string]*Provider, len(providers))
	for i := range providers {
		byName[providers[i].Name] = &providers[i]
	}
	var keyless []string
	seen := make(map[string]struct{})
	for _, spec := range fallbacks {
		name := spec
		if i := strings.IndexByte(spec, '/'); i >= 0 {
			name = spec[:i]
		}
		if _, dup := seen[name]; dup {
			continue
		}
		p, ok := byName[name]
		if !ok {
			continue
		}
		if !providerHasResolvableKey(p) {
			seen[name] = struct{}{}
			keyless = append(keyless, name)
		}
	}
	return keyless
}
