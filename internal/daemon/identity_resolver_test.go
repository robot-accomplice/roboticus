package daemon

import (
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/keystore"
)

func newTestKeystore(t *testing.T) *keystore.Keystore {
	t.Helper()
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: filepath.Join(t.TempDir(), "keystore.enc"), Passphrase: "test-pass"})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	return ks
}

// TestKeystoreIdentityResolver_NamespaceGate is the least-privilege invariant: the resolver
// resolves identity.* references (via the _api_key stored form) but REFUSES any non-identity key,
// even one that exists in the keystore — so a compromised turn cannot reach wallet_passphrase or
// provider keys through browser_type's identity_ref.
func TestKeystoreIdentityResolver_NamespaceGate(t *testing.T) {
	ks := newTestKeystore(t)
	_ = ks.Set("identity.email_api_key", "test.user@example.com")
	_ = ks.Set("wallet_passphrase", "SUPER-SECRET-WALLET")
	_ = ks.Set("deepseek_api_key", "sk-XXXXXXXX")

	r := newKeystoreIdentityResolver(ks)
	if r == nil {
		t.Fatal("resolver must be non-nil for an unlocked keystore")
	}
	if v, ok := r.Resolve("identity.email", ""); !ok || v != "test.user@example.com" {
		t.Fatalf("identity.email must resolve to the stored value; got %q ok=%v", v, ok)
	}
	for _, ref := range []string{"wallet_passphrase", "deepseek_api_key", "wallet.key", "deepseek", "", "identityx"} {
		if v, ok := r.Resolve(ref, ""); ok || v != "" {
			t.Fatalf("resolver must refuse non-identity ref %q; leaked %q ok=%v", ref, v, ok)
		}
	}
	if _, ok := r.Resolve("identity.nonexistent", ""); ok {
		t.Fatal("unknown identity ref must return ok=false, not a stale/empty leak")
	}
}

// TestKeystoreIdentityResolver_CredentialNamespace proves the resolver's second closed namespace:
// credential.* references resolve (via the _api_key stored form), while the least-privilege gate
// still refuses wallet_passphrase / provider keys through the same resolver.
func TestKeystoreIdentityResolver_CredentialNamespace(t *testing.T) {
	ks := newTestKeystore(t)
	_ = ks.Set("credential.portal_password_api_key", "p@ss1")
	// A credential resolves ONLY to the origin it is bound to; without this entry it does
	// not resolve at all, which is the point of the binding.
	_ = ks.Set("credential.portal_password.origin", "https://portal.example")
	_ = ks.Set("wallet_passphrase", "SUPER-SECRET-WALLET")

	r := newKeystoreIdentityResolver(ks)
	if v, ok := r.Resolve("credential.portal_password", "https://portal.example/login"); !ok || v != "p@ss1" {
		t.Fatalf("credential.portal_password must resolve to the stored value on its bound origin; got %q ok=%v", v, ok)
	}
	// The whole point: the same reference on a foreign origin yields nothing.
	if v, ok := r.Resolve("credential.portal_password", "https://evil.example/login"); ok || v != "" {
		t.Fatalf("credential resolved on a foreign origin; leaked %q ok=%v", v, ok)
	}
	// And an unbound credential does not resolve anywhere.
	_ = ks.Set("credential.unbound_api_key", "nope")
	if v, ok := r.Resolve("credential.unbound", "https://portal.example/login"); ok || v != "" {
		t.Fatalf("unbound credential resolved; leaked %q ok=%v", v, ok)
	}
	for _, ref := range []string{"wallet_passphrase", "credential", "credentialx", ""} {
		if v, ok := r.Resolve(ref, "https://portal.example/login"); ok || v != "" {
			t.Fatalf("resolver must refuse non-namespaced ref %q; leaked %q ok=%v", ref, v, ok)
		}
	}
}

// TestCredentialFieldCatalog_NamesOnly proves the credential prompt catalog exposes reference NAMES
// only (stripped of the _api_key storage suffix), never values, and never identity or other keys.
func TestCredentialFieldCatalog_NamesOnly(t *testing.T) {
	ks := newTestKeystore(t)
	_ = ks.Set("credential.portal_username_api_key", "sam@example.com")
	_ = ks.Set("credential.portal_password_api_key", "p@ss1")
	_ = ks.Set("identity.email_api_key", "sam@example.com")
	_ = ks.Set("wallet_passphrase", "SECRET")

	joined := strings.Join(credentialFieldCatalog(ks), " ")
	if !strings.Contains(joined, "credential.portal_username") || !strings.Contains(joined, "credential.portal_password") {
		t.Fatalf("catalog missing credential references: %q", joined)
	}
	for _, forbidden := range []string{"sam@example.com", "p@ss1", "identity.email", "wallet_passphrase", "SECRET", "_api_key"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("catalog leaked %q: %q", forbidden, joined)
		}
	}
}

// TestIdentityFieldCatalog_NamesOnly proves the prompt catalog exposes identity reference NAMES only
// (stripped of the _api_key storage suffix) and never values nor non-identity keys.
func TestIdentityFieldCatalog_NamesOnly(t *testing.T) {
	ks := newTestKeystore(t)
	_ = ks.Set("identity.email_api_key", "test.user@example.com")
	_ = ks.Set("identity.full_name_api_key", "Test User")
	_ = ks.Set("wallet_passphrase", "SECRET")

	joined := strings.Join(identityFieldCatalog(ks), " ")
	if !strings.Contains(joined, "identity.email") || !strings.Contains(joined, "identity.full_name") {
		t.Fatalf("catalog missing identity references: %q", joined)
	}
	for _, forbidden := range []string{"test.user@example.com", "Test User", "wallet_passphrase", "SECRET", "_api_key"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("catalog leaked %q: %q", forbidden, joined)
		}
	}
}
