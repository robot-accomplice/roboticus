package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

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
