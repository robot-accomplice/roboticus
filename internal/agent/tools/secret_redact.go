package tools

// Secret/PII redaction now lives in the domain-agnostic internal/redact package so the HTTP browser
// route can scrub CDP output without importing the agent package (the routes->agent architecture
// boundary forbids it). These thin re-exports keep the agent-side call sites (browser_native.go,
// loop_progress, loop_dispatch, and the daemon boot wiring) on the tools.* API unchanged. All share
// the single registered-secret state in the redact package.
import (
	"roboticus/internal/redact"
)

// RegisterSecretValues installs the operator's literal secret values; see redact.RegisterSecretValues.
func RegisterSecretValues(vals []string) { redact.RegisterSecretValues(vals) }

// RegisterIdentityValues installs the operator's identity values as word-boundary, no-length-floor
// scrub matchers; see redact.RegisterIdentityValues.
func RegisterIdentityValues(vals []string) { redact.RegisterIdentityValues(vals) }

// RegisterCredentialValues installs the operator's login secrets as exact-substring, no-length-floor
// scrub literals; see redact.RegisterCredentialValues.
func RegisterCredentialValues(vals []string) { redact.RegisterCredentialValues(vals) }

// RedactSecrets scrubs likely secrets from untrusted output; see redact.RedactSecrets.
func RedactSecrets(s string) (string, []string) { return redact.RedactSecrets(s) }

// RedactCookieValues structurally blanks cookie values in a CDP getCookies envelope; see redact.RedactCookieValues.
func RedactCookieValues(data []byte) []byte { return redact.RedactCookieValues(data) }

// RedactToolInput scrubs secrets from tool input before durable persistence; see redact.RedactToolInput.
func RedactToolInput(args string) string { return redact.RedactToolInput(args) }

// RefreshRedactionFromKeystore re-arms every scrub matcher from the CURRENT keystore, using the
// agent-side identity/credential ref prefixes. Call after ANY keystore mutation, not just at boot.
func RefreshRedactionFromKeystore(ks redact.KeystoreValues) {
	redact.RefreshFromKeystore(ks, IdentityRefPrefix, CredentialRefPrefix)
}
