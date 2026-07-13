package redact

import (
	"strings"
	"testing"
)

// TestRegisterIdentityValues_WordBoundaryNoFloor locks security-review finding 2: short identity
// values (below the 8-char secret floor) ARE scrubbed on read-back when standalone, but word
// boundaries prevent over-scrubbing them inside unrelated words.
func TestRegisterIdentityValues_WordBoundaryNoFloor(t *testing.T) {
	t.Cleanup(func() { RegisterIdentityValues(nil) })
	RegisterIdentityValues([]string{"US", "Sam"}) // both below minLiteralSecretLen

	red, _ := RedactSecrets("Nationality code: US on file")
	if strings.Contains(red, ": US ") {
		t.Fatalf("standalone short identity value must be scrubbed: %q", red)
	}
	if !strings.Contains(red, "[REDACTED:operator-secret]") {
		t.Fatalf("expected redaction marker: %q", red)
	}
	if over, _ := RedactSecrets("Please USE the online form"); !strings.Contains(over, "USE") {
		t.Fatalf("word boundary must not over-scrub 'US' inside 'USE': %q", over)
	}
	if over, _ := RedactSecrets("a work Sample document"); !strings.Contains(over, "Sample") {
		t.Fatalf("word boundary must not over-scrub 'Sam' inside 'Sample': %q", over)
	}
	if red, _ := RedactSecrets("Contact Sam today"); strings.Contains(red, "Sam ") {
		t.Fatalf("standalone 'Sam' must be scrubbed: %q", red)
	}
}

// TestRegisterCredentialValues_ExactSubstringNoFloor locks the credential scrub contract: a SHORT
// password containing non-word characters is scrubbed on read-back — the case both the 8-char secret
// floor (RegisterSecretValues skips it) and word-boundary matching (RegisterIdentityValues would not
// fire around '@'/'!') miss.
func TestRegisterCredentialValues_ExactSubstringNoFloor(t *testing.T) {
	t.Cleanup(func() { RegisterCredentialValues(nil) })
	RegisterCredentialValues([]string{"p@ss1"}) // 5 chars, below the secret floor, non-word chars

	red, hits := RedactSecrets("Login echoed back: p@ss1 (bad)")
	if strings.Contains(red, "p@ss1") {
		t.Fatalf("short credential value must be scrubbed on read-back: %q", red)
	}
	if !strings.Contains(red, "[REDACTED:operator-credential]") {
		t.Fatalf("expected credential redaction marker: %q", red)
	}
	found := false
	for _, h := range hits {
		if h == "operator_credential" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected operator_credential hit for RCA trail; got %v", hits)
	}
}
