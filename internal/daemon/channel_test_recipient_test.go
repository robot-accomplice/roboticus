package daemon

import (
	"testing"

	"roboticus/internal/core"
)

// With no channel allow-list, a test send must default to the AUTHORITATIVE OPERATOR
// (their onboarding-captured id) instead of failing with "no test recipient".
func TestTestRecipientFor_FallsBackToOperator(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Security.OperatorSenderIDs = []string{"999111"}
	got, err := testRecipientFor(&cfg, "telegram")
	if err != nil {
		t.Fatalf("expected operator fallback, got error: %v", err)
	}
	if got != "999111" {
		t.Fatalf("recipient = %q, want the operator id", got)
	}
}

// A manual trusted-sender id is the secondary fallback after the operator id.
func TestTestRecipientFor_FallsBackToTrustedSender(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Security.TrustedSenderIDs = []string{"trusted-1"}
	got, err := testRecipientFor(&cfg, "signal")
	if err != nil {
		t.Fatalf("expected trusted-sender fallback, got error: %v", err)
	}
	if got != "trusted-1" {
		t.Fatalf("recipient = %q, want the trusted sender id", got)
	}
}

// With nothing resolvable, it still errors (clearly), rather than sending to nobody.
func TestTestRecipientFor_NoRecipientErrors(t *testing.T) {
	cfg := core.DefaultConfig()
	if _, err := testRecipientFor(&cfg, "telegram"); err == nil {
		t.Fatal("expected an error when no recipient (allow-list, operator, or trusted sender) is resolvable")
	}
}
