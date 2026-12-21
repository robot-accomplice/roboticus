package redact

import (
	"strings"
	"testing"
)

type fakeKeystore map[string]string

func (f fakeKeystore) List() []string {
	keys := make([]string, 0, len(f))
	for k := range f {
		keys = append(keys, k)
	}
	return keys
}

func (f fakeKeystore) GetOrEmpty(name string) string { return f[name] }

func TestRefreshFromKeystore_DoesNotScrubIdentityInCredentials(t *testing.T) {
	t.Cleanup(func() {
		RegisterSecretValues(nil)
		RegisterIdentityValues(nil)
		RegisterCredentialValues(nil)
	})

	ks := fakeKeystore{
		"identity.email_api_key": "jonathan@example.com",
		"identity.full_name":     "Jonathan Machen",
		"deepseek_api_key":       "sk-live-secret-value-12345678",
	}
	RefreshFromKeystore(ks, IdentityKeyPrefix, CredentialKeyPrefix)

	input := `email=jonathan@example.com name=Jonathan Machen key=sk-live-secret-value-12345678`

	// Credentials() must scrub real API keys while leaving operator identity intact.
	credOut, _ := Credentials(input)
	if strings.Contains(credOut, "sk-live-secret-value-12345678") {
		t.Fatalf("Credentials() leaked real API key: %q", credOut)
	}
	if !strings.Contains(credOut, "jonathan@example.com") || !strings.Contains(credOut, "Jonathan Machen") {
		t.Fatalf("Credentials() must not scrub operator identity values: %q", credOut)
	}

	// RedactSecrets() (untrusted remote inputs) must still scrub BOTH identity and credentials.
	remoteOut, _ := RedactSecrets(input)
	if strings.Contains(remoteOut, "jonathan@example.com") || strings.Contains(remoteOut, "Jonathan Machen") {
		t.Fatalf("RedactSecrets() must scrub operator identity on untrusted remote inputs: %q", remoteOut)
	}
	if strings.Contains(remoteOut, "sk-live-secret-value-12345678") {
		t.Fatalf("RedactSecrets() leaked real API key: %q", remoteOut)
	}
}
