package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/redact"
)

// TestRedactCookieValues is the regression guard for the get_cookies redaction gap (QA-1): the CDP
// Network.getCookies envelope puts the secret under a "value" key that the credential token patterns
// (keyed on name<delimiter>value) cannot match, so cookie values must be scrubbed structurally.
func TestRedactCookieValues(t *testing.T) {
	in := []byte(`{"cookies":[{"name":"sessionid","value":"abc123SECRETdef456ghi","domain":".x.com"},{"name":"theme","value":"dark"}]}`)
	out := RedactCookieValues(in)
	if strings.Contains(string(out), "abc123SECRETdef456ghi") {
		t.Fatalf("cookie value leaked: %s", out)
	}
	var env struct {
		Cookies []map[string]any `json:"cookies"`
	}
	if err := json.Unmarshal(out, &env); err != nil {
		t.Fatalf("redacted cookies must stay valid JSON: %v (%s)", err, out)
	}
	if len(env.Cookies) != 2 || env.Cookies[0]["name"] != "sessionid" || env.Cookies[0]["domain"] != ".x.com" {
		t.Fatalf("cookie name/other fields must survive: %+v", env.Cookies)
	}
	if env.Cookies[0]["value"] != "[REDACTED:cookie]" {
		t.Fatalf("cookie value must be redacted, got %v", env.Cookies[0]["value"])
	}
	// Non-envelope input (e.g. read_page JSON) is a pass-through no-op.
	plain := []byte(`{"url":"https://x","text":"hello world"}`)
	if string(RedactCookieValues(plain)) != string(plain) {
		t.Fatalf("non-envelope input must be unchanged, got %s", RedactCookieValues(plain))
	}
}

func TestRedactSecrets_Patterns(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		absent string // a secret substring that must NOT survive
	}{
		{"openai", `the key is sk-abcdef0123456789ABCDEFghij and more`, "sk-abcdef0123456789ABCDEF"},
		{"jwt", `token=eyJhbGciOi.eyJzdWIiOiJ.SflKxwRJSMeKKF2QT4`, "eyJhbGciOi.eyJzdWIiOiJ.SflKxwRJSMeKKF2QT4"},
		{"aws", `AKIAIOSFODNN7EXAMPLE in the page`, "AKIAIOSFODNN7EXAMPLE"},
		{"bearer", `Authorization: Bearer abcdef0123456789ghijkl`, "abcdef0123456789ghijkl"},
		{"github", `ghp_0123456789abcdefABCDEF0123456789abcd`, "ghp_0123456789abcdef"},
		{"secret_kv", `{"api_key": "s0m3-l0ng-s3cr3t-v4lue-x"}`, "s0m3-l0ng-s3cr3t-v4lue-x"},
	}
	for _, c := range cases {
		out, hits := RedactSecrets(c.in)
		if strings.Contains(out, c.absent) {
			t.Errorf("%s: secret survived redaction: %q -> %q", c.name, c.in, out)
		}
		if len(hits) == 0 {
			t.Errorf("%s: expected a redaction hit, got none", c.name)
		}
		if !strings.Contains(out, "[REDACTED:") {
			t.Errorf("%s: expected a redaction marker in %q", c.name, out)
		}
	}
}

func TestRedactSecrets_OperatorValues(t *testing.T) {
	RegisterSecretValues([]string{"my-wallet-passphrase-1234", "short", "sk-provider-key-abcdef123456"})
	defer RegisterSecretValues(nil) // reset for other tests

	out, hits := RedactSecrets("page echoed my-wallet-passphrase-1234 back at us")
	if strings.Contains(out, "my-wallet-passphrase-1234") {
		t.Fatalf("operator secret survived: %q", out)
	}
	if len(hits) == 0 || hits[0] != "operator_secret" {
		t.Fatalf("expected operator_secret hit, got %v", hits)
	}
	// A too-short value must NOT be registered (false-positive guard).
	out2, _ := RedactSecrets("the word short appears here")
	if strings.Contains(out2, "[REDACTED") {
		t.Errorf("short value should not be redacted: %q", out2)
	}
}

func TestRedactSecrets_CleanContentUntouched(t *testing.T) {
	clean := "Example Domain\nThis domain is for use in documentation examples.\nLearn more"
	out, hits := RedactSecrets(clean)
	if out != clean || len(hits) != 0 {
		t.Errorf("clean content altered: %q hits=%v", out, hits)
	}
}

func TestRedactSecrets_PreservesJSON(t *testing.T) {
	in := `{"access_token":"abcxyz1234567890ABCDEF","ok":true}`
	out, hits := RedactSecrets(in)
	if !json.Valid([]byte(out)) {
		t.Fatalf("redaction produced invalid JSON: %q", out)
	}
	if strings.Contains(out, "abcxyz1234567890ABCDEF") {
		t.Fatalf("token survived: %q", out)
	}
	if len(hits) == 0 {
		t.Fatal("expected a hit")
	}
}

func TestRedactSecrets_SessionCookie(t *testing.T) {
	in := "document.cookie -> PHPSESSID=a1b2c3d4e5f6g7h8i9j0; other=plain"
	out, _ := RedactSecrets(in)
	if strings.Contains(out, "a1b2c3d4e5f6g7h8i9j0") {
		t.Fatalf("session cookie survived: %q", out)
	}
}

// The agent-side ref prefixes and the redact-side constants MUST agree: internal/api/routes
// cannot import the agent package, so it re-arms redaction using the redact copies. If the two
// drift, identity/credential values silently lose their no-length-floor scrub -- a leak whose
// only symptom is the absence of redaction.
func TestRefPrefixesMatchRedactConstants(t *testing.T) {
	if IdentityRefPrefix != redact.IdentityKeyPrefix {
		t.Fatalf("identity prefix drift: tools=%q redact=%q", IdentityRefPrefix, redact.IdentityKeyPrefix)
	}
	if CredentialRefPrefix != redact.CredentialKeyPrefix {
		t.Fatalf("credential prefix drift: tools=%q redact=%q", CredentialRefPrefix, redact.CredentialKeyPrefix)
	}
}
