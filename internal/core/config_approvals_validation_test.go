package core

import (
	"errors"
	"strings"
	"testing"
)

// TestValidateApprovalRules_RefusesMalformedRules proves the daemon refuses to start on a bad
// [[approvals.rules]] entry rather than dropping it.
//
// A dropped rule is silent, and its direction is unknowable: an "ask" or "deny" the operator wrote
// and the framework ignored is a fail-open. Refusing the config puts the error in front of the
// operator while they are still editing it.
func TestValidateApprovalRules_RefusesMalformedRules(t *testing.T) {
	cases := []struct {
		name     string
		rule     ApprovalRule
		wantPart string
	}{
		{
			name:     "unknown action",
			rule:     ApprovalRule{Name: "r", Tool: "send_email", Field: "to", Pattern: ".", Action: "warn"},
			wantPart: "action must be",
		},
		{
			name:     "missing tool",
			rule:     ApprovalRule{Name: "r", Field: "to", Pattern: ".", Action: ApprovalActionAsk},
			wantPart: "tool is required",
		},
		{
			name:     "missing field",
			rule:     ApprovalRule{Name: "r", Tool: "send_email", Pattern: ".", Action: ApprovalActionAsk},
			wantPart: "field is required",
		},
		{
			name:     "missing pattern",
			rule:     ApprovalRule{Name: "r", Tool: "send_email", Field: "to", Action: ApprovalActionAsk},
			wantPart: "pattern is required",
		},
		{
			name:     "uncompilable pattern",
			rule:     ApprovalRule{Name: "r", Tool: "send_email", Field: "to", Pattern: "([unclosed", Action: ApprovalActionAsk},
			wantPart: "does not compile",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{}
			c.Approvals.Rules = []ApprovalRule{tc.rule}
			err := c.validateApprovalRules()
			if err == nil {
				t.Fatalf("accepted a malformed rule")
			}
			if !errors.Is(err, ErrConfig) {
				t.Errorf("error does not wrap ErrConfig: %v", err)
			}
			if !strings.Contains(err.Error(), tc.wantPart) {
				t.Errorf("error %q does not say %q", err, tc.wantPart)
			}
			// The operator has to find the line. The message names the rule.
			if !strings.Contains(err.Error(), "approvals.r:") {
				t.Errorf("error %q does not name the rule", err)
			}
		})
	}
}

// TestValidateApprovalRules_UnnamedRuleIsIdentifiedByIndex proves an operator who left the name
// out still gets a locatable error. Without this the message points at nothing.
func TestValidateApprovalRules_UnnamedRuleIsIdentifiedByIndex(t *testing.T) {
	c := &Config{}
	c.Approvals.Rules = []ApprovalRule{
		{Tool: "send_email", Field: "to", Pattern: ".", Action: ApprovalActionAsk},
		{Tool: "send_email", Field: "to", Pattern: ".", Action: "nonsense"},
	}
	err := c.validateApprovalRules()
	if err == nil || !strings.Contains(err.Error(), "approvals.rules[1]:") {
		t.Fatalf("error = %v, want it to name rules[1]", err)
	}
}

// TestValidateApprovalRules_AcceptsAValidRule guards against a validator that refuses everything.
func TestValidateApprovalRules_AcceptsAValidRule(t *testing.T) {
	c := &Config{}
	c.Approvals.Rules = []ApprovalRule{
		{Name: "external recipient", Tool: "send_email", Field: "to", Pattern: `@example\.com$`, Action: ApprovalActionAsk},
		{Name: "block press", Tool: "send_email", Field: "to", Pattern: `^press@`, Action: ApprovalActionDeny},
		{Name: "internal is fine", Tool: "send_email", Field: "to", Pattern: `@corp\.internal$`, Action: ApprovalActionAllow},
	}
	if err := c.validateApprovalRules(); err != nil {
		t.Fatalf("refused a valid rule set: %v", err)
	}
}

// TestValidateApprovers_RefusesBlankEntry proves a blank approvals.approvers entry stops startup.
//
// The manager compares operator ids exactly. A blank entry would admit a decision that carries no
// operator id at all, which is the one identity the list must never admit. A typo such as "" from
// a templated config must fail at startup, not open the gate.
func TestValidateApprovers_RefusesBlankEntry(t *testing.T) {
	for _, entry := range []string{"", "  "} {
		cfg := Config{Approvals: ApprovalsConfig{Approvers: []string{"alice", entry}}}
		err := cfg.validateApprovalRules()
		if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "approvers") {
			t.Errorf("entry %q: err = %v, want an approvers ErrConfig", entry, err)
		}
	}
	cfg := Config{Approvals: ApprovalsConfig{Approvers: []string{"alice", "bob"}}}
	if err := cfg.validateApprovalRules(); err != nil {
		t.Errorf("valid approvers refused: %v", err)
	}
}
