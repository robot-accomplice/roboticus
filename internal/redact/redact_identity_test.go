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
