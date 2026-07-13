package daemon

import (
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// identityResolverForConfig returns the identity resolver ONLY when the browser backend is the
// confined native CDP path. Other backends (e.g. the agent_browser subprocess) pass tool values as
// os/exec argv, which would expose the operator's resolved PII via ps / /proc/<pid>/cmdline; on those
// backends identity_ref fails loud ("identity resolver unavailable") rather than leaking. (Security
// review finding 4.)
func identityResolverForConfig(cfg *core.Config, ks *core.Keystore) agenttools.IdentityResolver {
	backend := strings.ToLower(strings.TrimSpace(cfg.Browser.Backend))
	if backend != "" && backend != strings.ToLower(core.DefaultBrowserBackend) {
		return nil
	}
	return newKeystoreIdentityResolver(ks)
}

// keystoreIdentityResolver is the resolve-only, identity.*-scoped view over the operator's keystore
// that backs browser_type's identity_ref injection. It gates on the "identity." prefix BEFORE any
// keystore access, so it can never read wallet_passphrase, provider *_api_key, or tokens — the agent
// emits a reference from a closed namespace, never a filesystem path or a raw keystore handle.
type keystoreIdentityResolver struct{ ks *core.Keystore }

// newKeystoreIdentityResolver returns a resolver over ks, or nil when there is no unlocked keystore
// (which disables identity_ref cleanly — the tool then reports "identity resolver unavailable").
func newKeystoreIdentityResolver(ks *core.Keystore) agenttools.IdentityResolver {
	if ks == nil || !ks.IsUnlocked() {
		return nil
	}
	return keystoreIdentityResolver{ks: ks}
}

func (r keystoreIdentityResolver) Resolve(ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if !agenttools.IsIdentityRef(ref) { // namespace gate, before any keystore access
		return "", false
	}
	// identity.email was stored under identity.email_api_key (keystoreSetName canonicalization);
	// try the raw name first (future writes may fix that), then the _api_key form.
	if v := r.ks.GetOrEmpty(ref); v != "" {
		return v, true
	}
	if v := r.ks.GetOrEmpty(identityStoredKey(ref)); v != "" {
		return v, true
	}
	return "", false
}

// identityFieldCatalog returns the NAMES ONLY of identity references stored in the keystore
// ("identity.email", "identity.full_name", ...) for the agent's prompt catalog. It never returns
// values, and strips the "_api_key" storage suffix so the names match the reference the agent passes.
func identityFieldCatalog(ks *core.Keystore) []string {
	if ks == nil || !ks.IsUnlocked() {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, name := range ks.List() {
		lower := strings.ToLower(strings.TrimSpace(name))
		if !strings.HasPrefix(lower, agenttools.IdentityRefPrefix) {
			continue
		}
		ref := strings.TrimSuffix(lower, "_api_key")
		if _, dup := seen[ref]; dup {
			continue
		}
		seen[ref] = struct{}{}
		out = append(out, ref)
	}
	return out
}

// identityStoredKey maps a reference ("identity.email") to the canonical stored key
// ("identity.email_api_key"), matching keystoreSetName / CanonicalProviderKeystoreName.
func identityStoredKey(ref string) string {
	lower := strings.ToLower(strings.TrimSpace(ref))
	if strings.HasSuffix(lower, "_api_key") {
		return lower
	}
	return lower + "_api_key"
}
