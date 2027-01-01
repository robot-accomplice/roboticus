package policy

import (
	"testing"

	"roboticus/internal/core"
)

func withRole(role string) *core.SecurityClaim {
	return &core.SecurityClaim{PrincipalResolution: &core.PrincipalResolution{Role: role}}
}

func TestRoleToolPolicyRule_Enforces(t *testing.T) {
	policies := map[string]*core.RoleToolPolicy{
		"peer": {Role: "peer", Mode: core.RoleToolPolicyDeny, Tools: []string{"bash"}},
	}
	rule := &roleToolPolicyRule{load: func(role string) *core.RoleToolPolicy { return policies[role] }}

	cases := []struct {
		name   string
		req    *ToolCallRequest
		denied bool
	}{
		{"peer denied a listed tool", &ToolCallRequest{ToolName: "bash", SecurityClaim: withRole("peer")}, true},
		{"peer allowed an unlisted tool", &ToolCallRequest{ToolName: "recall_memory", SecurityClaim: withRole("peer")}, false},
		{"role without a policy is allowed", &ToolCallRequest{ToolName: "bash", SecurityClaim: withRole("operator")}, false},
		{"no claim is a no-op allow", &ToolCallRequest{ToolName: "bash"}, false},
		{"claim without a role is allowed", &ToolCallRequest{ToolName: "bash", SecurityClaim: &core.SecurityClaim{}}, false},
	}
	for _, c := range cases {
		if got := rule.Evaluate(c.req, nil).Denied(); got != c.denied {
			t.Errorf("%s: denied=%v want %v", c.name, got, c.denied)
		}
	}
	// A nil loader is a no-op even for a would-be-denied tool.
	if (&roleToolPolicyRule{load: nil}).Evaluate(&ToolCallRequest{ToolName: "bash", SecurityClaim: withRole("peer")}, nil).Denied() {
		t.Error("a nil loader must be a no-op allow")
	}
}

func TestNewEngine_WiresRoleToolPolicyOnlyWhenLoaderSet(t *testing.T) {
	// recall_memory is authority-safe, so the OTHER rules allow it for an operator —
	// isolating the role policy as the sole reason for denial.
	claim := withRole("peer")
	claim.Authority = core.AuthorityOperator
	req := &ToolCallRequest{ToolName: "recall_memory", Authority: core.AuthorityOperator, SecurityClaim: claim}

	cfg := DefaultConfig()
	cfg.RoleToolPolicyLoader = func(role string) *core.RoleToolPolicy {
		if role == "peer" {
			return &core.RoleToolPolicy{Mode: core.RoleToolPolicyDeny, Tools: []string{"recall_memory"}}
		}
		return nil
	}
	dec := NewEngine(cfg).EvaluateWithTools(req, nil)
	if !dec.Denied() || dec.Rule != "role_tool_policy" {
		t.Fatalf("engine with a loader must deny via role_tool_policy, got denied=%v rule=%q", dec.Denied(), dec.Rule)
	}

	// Without a loader the role rule is absent, so the same call is not denied by it.
	if NewEngine(DefaultConfig()).EvaluateWithTools(req, nil).Denied() {
		t.Fatal("engine without a loader must not deny via role policy")
	}
}
