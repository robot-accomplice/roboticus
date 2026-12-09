package tools

import (
	"encoding/json"
	"regexp"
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
