package core

import "strings"

// CanonicalProviderKeystoreName normalizes operator-facing provider key names
// to the single keystore identity used by runtime provider dispatch.
func CanonicalProviderKeystoreName(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	key = strings.TrimPrefix(key, "keystore:")
	if strings.HasPrefix(strings.ToLower(key), "provider_key:") {
		provider := strings.TrimSpace(key[len("provider_key:"):])
		if provider == "" {
			return ""
		}
		return "provider_key:" + strings.ToLower(provider)
	}

	lower := strings.ToLower(key)
	if strings.HasSuffix(lower, "_api_key") {
		return lower
	}
	return lower + "_api_key"
}

// ProviderKeystoreNames returns every supported keystore key identity for a
// provider or operator-supplied alias, in lookup priority order.
func ProviderKeystoreNames(key string) []string {
	canonical := CanonicalProviderKeystoreName(key)
	if canonical == "" {
		return nil
	}
	names := []string{canonical}
	if !strings.HasPrefix(canonical, "provider_key:") {
		provider := strings.TrimSuffix(canonical, "_api_key")
		if provider != "" {
			names = append(names, "provider_key:"+provider)
		}
	}
	return names
}

// ProviderKeyLookupNames builds the runtime lookup cascade for a provider.
// Explicit api_key_ref stays first, but is normalized through the same seam as
// operator CLI and dashboard input.
func ProviderKeyLookupNames(providerName, apiKeyRef string) []string {
	seen := map[string]bool{}
	var out []string
	addCanonical := func(names ...string) {
		for _, name := range names {
			if name = CanonicalProviderKeystoreName(name); name == "" || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, name)
		}
	}
	addRaw := func(name string) {
		name = strings.TrimSpace(strings.TrimPrefix(name, "keystore:"))
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	if strings.TrimSpace(apiKeyRef) != "" {
		addCanonical(apiKeyRef)
		addRaw(apiKeyRef)
	}
	for _, name := range ProviderKeystoreNames(providerName) {
		addCanonical(name)
	}
	return out
}
