package daemon

import (
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
)

func newTestKeystore(t *testing.T) *core.Keystore {
	t.Helper()
	ks, err := core.OpenKeystore(core.KeystoreConfig{Path: filepath.Join(t.TempDir(), "keystore.enc"), Passphrase: "test-pass"})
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
	if v, ok := r.Resolve("identity.email"); !ok || v != "test.user@example.com" {
		t.Fatalf("identity.email must resolve to the stored value; got %q ok=%v", v, ok)
	}
	for _, ref := range []string{"wallet_passphrase", "deepseek_api_key", "wallet.key", "deepseek", "", "identityx"} {
		if v, ok := r.Resolve(ref); ok || v != "" {
			t.Fatalf("resolver must refuse non-identity ref %q; leaked %q ok=%v", ref, v, ok)
		}
	}
	if _, ok := r.Resolve("identity.nonexistent"); ok {
		t.Fatal("unknown identity ref must return ok=false, not a stale/empty leak")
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
