package tools

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// The account description said "(default: the primary account)", so the model sent
// account="primary", which no config defines, and the send failed (2026-12-05 13:35, turn bb9dd355:
// unknown mail account "primary"). Every account name the description puts in quotes must be one
// that pickAccount accepts, and the description must name one.
func TestMailAccountSchemaNamesAnAccountThatResolves(t *testing.T) {
	var props map[string]struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal([]byte("{"+mailAccountSchema+"}"), &props); err != nil {
		t.Fatalf("mailAccountSchema is not valid JSON members: %v", err)
	}
	desc := props["account"].Description
	names := regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(desc, -1)
	if len(names) == 0 {
		t.Fatalf("the account description names no account the model can send: %q", desc)
	}
	for _, m := range names {
		if _, err := pickAccount(m[1], "primary-seam", map[string]string{}); err != nil {
			t.Fatalf("the description offers %q, which does not resolve: %v", m[1], err)
		}
	}
}

func TestPickAccountWithAliases_ResolvesConfiguredEmailAndShowsAddressOnError(t *testing.T) {
	aliases := map[string]string{
		"duncan@outrider.ae": "default",
		"work@example.com":   "work",
	}
	others := map[string]string{"work": "work-seam"}

	if got, err := pickAccountWithAliases("Duncan@Outrider.ae", "primary-seam", others, aliases); err != nil || got != "primary-seam" {
		t.Fatalf("alias for primary = (%q, %v), want (primary-seam, nil)", got, err)
	}
	if got, err := pickAccountWithAliases("work@example.com", "primary-seam", others, aliases); err != nil || got != "work-seam" {
		t.Fatalf("alias for secondary = (%q, %v), want (work-seam, nil)", got, err)
	}
	_, err := pickAccountWithAliases("jon@outrider.ae", "primary-seam", others, aliases)
	if err == nil {
		t.Fatal("unconfigured email address must not silently fall back to primary")
	}
	if !strings.Contains(err.Error(), "default (duncan@outrider.ae)") || !strings.Contains(err.Error(), "work (work@example.com)") {
		t.Fatalf("error should display configured email aliases so the model stops guessing: %v", err)
	}
}
