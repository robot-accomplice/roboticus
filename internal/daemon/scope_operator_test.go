package daemon

import (
	"context"
	"testing"

	"roboticus/internal/core"
)

// Facts from messages stored before message authority was recorded are judged by their session
// scope. The answer must be the one an inbound message from that chat gets today: the operator's
// chat is the operator's, while a mailbox, another chat and an API or machine scope are not.
func TestScopeIsOperatorUsesTheInboundAuthorityRules(t *testing.T) {
	cfg := core.DefaultConfig()
	// The mailbox is trusted and named as the operator too: email still never reaches operator,
	// because a From address without authentication can be forged.
	cfg.Security.TrustedSenderIDs = []string{"42", "<boss@example.com>"}
	cfg.Security.OperatorSenderIDs = []string{"telegram:42", "email:<boss@example.com>"}
	d := &Daemon{cfg: &cfg}
	ctx := context.Background()
	for scope, want := range map[string]bool{
		"telegram:42":              true,
		"telegram:77":              false,
		"email:<boss@example.com>": false,
		"api:42":                   false,
		":42":                      false,
		"42":                       false,
	} {
		if got := d.scopeIsOperator(ctx, scope); got != want {
			t.Errorf("scopeIsOperator(%q) = %v, want %v", scope, got, want)
		}
	}
}
