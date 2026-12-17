package core

import (
	"strings"
	"testing"
)

// The operator's own address reaches the prompt, so "send me" has an address that is not a guess
// from memory.
func TestFormatOperatorContext_NamesTheOperatorsOwnEmail(t *testing.T) {
	op := OperatorConfig{Identity: OperatorIdentity{Name: "Op", Emails: []string{"me@example.com", "work@example.com"}}}
	if got := FormatOperatorContext(op); !strings.Contains(got, "Operator's own email: me@example.com, work@example.com") {
		t.Fatalf("operator context = %q, want the operator's own email line", got)
	}
}
