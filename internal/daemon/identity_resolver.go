package daemon

import (
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/keystore"
)

// identityResolverForConfig returns the identity/credential resolver ONLY when the browser backend is
// the confined native CDP path. Other backends (e.g. the agent_browser subprocess) pass tool values
// as os/exec argv, which would expose the operator's resolved PII — or, worse, a resolved password —
// via ps / /proc/<pid>/cmdline; on those backends identity_ref/credential_ref fail loud ("identity
// resolver unavailable") rather than leaking. (Security review finding 4.)
func identityResolverForConfig(cfg *core.Config, ks *keystore.Keystore) agenttools.IdentityResolver {
	backend := strings.ToLower(strings.TrimSpace(cfg.Browser.Backend))
	if backend != "" && backend != strings.ToLower(core.DefaultBrowserBackend) {
		return nil
	}
	return newKeystoreIdentityResolver(ks)
}

// keystoreIdentityResolver is the resolve-only view over the operator's keystore that backs
// browser_type's identity_ref/credential_ref injection. It gates on the "identity." / "credential."
// prefixes BEFORE any keystore access, so it can never read wallet_passphrase, provider *_api_key, or
// tokens — the agent emits a reference from a closed namespace, never a filesystem path or a raw
// keystore handle.
type keystoreIdentityResolver struct{ ks *keystore.Keystore }

// newKeystoreIdentityResolver returns a resolver over ks, or nil when there is no unlocked keystore
// (which disables identity_ref/credential_ref cleanly — the tool then reports "identity resolver
// unavailable").
func newKeystoreIdentityResolver(ks *keystore.Keystore) agenttools.IdentityResolver {
	if ks == nil || !ks.IsUnlocked() {
		return nil
	}
	return keystoreIdentityResolver{ks: ks}
}

func (r keystoreIdentityResolver) Resolve(ref string, destinationOrigin string) (string, bool) {
	ref = strings.TrimSpace(ref)
	// Namespace gate, before any keystore access: only the two closed reference namespaces resolve.
	if !agenttools.IsIdentityRef(ref) && !agenttools.IsCredentialRef(ref) {
		return "", false
	}
	// ORIGIN GATE for credentials, enforced HERE rather than by the caller. A login secret
	// typed into the wrong origin is compromised the moment it lands, so the value is not
	// produced at all unless the destination matches the binding. No binding => no resolve.
	if agenttools.IsCredentialRef(ref) {
		bound, ok := r.AuthorizedOrigin(ref)
		if !ok || !agenttools.SameOrigin(bound, destinationOrigin) {
			return "", false
		}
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
func identityFieldCatalog(ks *keystore.Keystore) []string {
	return refFieldCatalog(ks, agenttools.IdentityRefPrefix)
}

// credentialFieldCatalog returns the NAMES ONLY of credential references stored in the keystore
// ("credential.portal_username", ...) for the agent's prompt catalog. Names only, never values.
func credentialFieldCatalog(ks *keystore.Keystore) []string {
	return refFieldCatalog(ks, agenttools.CredentialRefPrefix)
}

// refFieldCatalog returns the names-only catalog of keystore references carrying prefix, stripping the
// "_api_key" storage suffix so each name matches the reference the agent passes. Shared by the
// identity and credential catalogs so both stay in lockstep with the storage-key canonicalization.
func refFieldCatalog(ks *keystore.Keystore, prefix string) []string {
	if ks == nil || !ks.IsUnlocked() {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, name := range ks.List() {
		lower := strings.ToLower(strings.TrimSpace(name))
		if !strings.HasPrefix(lower, prefix) {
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

// MatchesIdentity reports whether literal is EXACTLY one of the operator's stored IDENTITY values,
// returning the reference NAME it matched and never the value.
//
// It exists because browser_type could refuse text:"identity.first_name" (a reference NAME) while
// happily typing the operator's ACTUAL name. Recorded on gate run 5: refused on identity_ref because
// the target was not typeable, the agent retried the same field with the real name as literal text --
// caught only because the element was still a link.
//
// The comparison is HERE, behind the resolve-only port, so the tools layer never enumerates identity
// values in order to check one. It reuses refFieldCatalog, so the set of fields stays in lockstep with
// the storage-key canonicalization rather than growing a second enumerator that could drift.
//
// IDENTITY ONLY, never credentials: a password is never legitimately typed as literal text, and
// answering "that is your credential.X" would confirm a secret's value to anyone who can read the
// trail. Credential literals are caught by the value-source rules instead.
//
// EXACT match (trimmed, case-insensitive), never substring: the operator's first name inside a
// sentence, or a city that happens to be theirs, are not disclosures of a field -- and substring
// matching on a short value would refuse half the web.
func (r keystoreIdentityResolver) MatchesIdentity(literal string) (string, bool) {
	needle := strings.TrimSpace(literal)
	if needle == "" {
		return "", false
	}
	for _, ref := range refFieldCatalog(r.ks, agenttools.IdentityRefPrefix) {
		v, ok := r.Resolve(ref, "")
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		if strings.EqualFold(needle, strings.TrimSpace(v)) {
			return ref, true
		}
	}
	return "", false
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

// credentialOriginSuffix is the keystore entry holding the origin a credential may be
// typed into: `credential.portal_password` is bound by `credential.portal_password.origin`.
const credentialOriginSuffix = ".origin"

// AuthorizedOrigin returns the origin a credential reference is bound to.
//
// Identity references (the operator's own PII) are NOT origin-bound: they are the same
// data the operator types into forms themselves, and binding every field to a site would
// make the feature unusable without reducing the real risk. Credentials are different --
// a password typed into the wrong origin is compromised the moment it lands -- so a
// credential with no binding resolves ok=false and the fill is refused.
func (r keystoreIdentityResolver) AuthorizedOrigin(ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if !agenttools.IsCredentialRef(ref) {
		return "", false
	}
	if v := strings.TrimSpace(r.ks.GetOrEmpty(ref + credentialOriginSuffix)); v != "" {
		return v, true
	}
	if v := strings.TrimSpace(r.ks.GetOrEmpty(identityStoredKey(ref + credentialOriginSuffix))); v != "" {
		return v, true
	}
	return "", false
}
