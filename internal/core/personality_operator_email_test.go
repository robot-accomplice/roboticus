package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The operator's own address reaches the prompt, so "send me" has an address that is not a guess
// from memory.
func TestFormatOperatorContext_NamesTheOperatorsOwnEmail(t *testing.T) {
	op := OperatorConfig{Identity: OperatorIdentity{Name: "Op", Emails: []OperatorEmail{{Address: "me@example.com", Label: "personal"}, {Address: "work@example.com", Label: "work"}}}}
	if got := FormatOperatorContext(op); !strings.Contains(got, "Operator's own email: me@example.com (personal), work@example.com (work)") {
		t.Fatalf("operator context = %q, want the operator's own email line", got)
	}
}

// An address without a label (or a label without an address) is a profile error, reported at boot,
// not an address the agent half knows.
func TestLoadOperatorConfig_EachEmailNeedsAddressAndLabel(t *testing.T) {
	for name, body := range map[string]string{
		"no label":   "[[identity.emails]]\naddress = \"me@example.com\"\n",
		"no address": "[[identity.emails]]\nlabel = \"work\"\n",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "OPERATOR.toml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOperatorConfig(dir, ""); err == nil || !strings.Contains(err.Error(), "address and label") {
			t.Errorf("%s: err = %v, want an error naming address and label", name, err)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "OPERATOR.toml"), []byte("[[identity.emails]]\naddress = \"me@example.com\"\nlabel = \"personal\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	op, err := LoadOperatorConfig(dir, "")
	if err != nil || len(op.Identity.Emails) != 1 || op.Identity.Emails[0].Label != "personal" {
		t.Fatalf("op = %+v, err = %v; want one labelled address", op.Identity.Emails, err)
	}
}
