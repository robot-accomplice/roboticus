package policy

// v1.4.0 ADVERSARIAL suite — per-role tool policy (attack #1).
//
// These tests are ATTACKS: they drive the REAL policy engine (NewEngine + the
// injected RoleToolPolicyLoader) the way the daemon wires it, and assert the
// guard HELD (attack blocked) or would flag a BREAK (attack succeeded). Each
// test names the attack in its doc comment and asserts the concrete outcome.
//
// Attack surface: internal/agent/policy/role_tool_policy_rule.go +
// internal/core/rbac_tool_policy.go, threaded through SecurityClaim.PrincipalResolution.

import (
	"testing"

	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// loaderFor returns a RoleToolPolicyLoader that serves exactly one role's policy,
// mirroring the daemon closing over the RBAC repo.
func loaderFor(pol *core.RoleToolPolicy) RoleToolPolicyLoader {
	return func(role string) *core.RoleToolPolicy {
		if pol != nil && role == pol.Role {
			return pol
		}
		return nil
	}
}

// engineWithPolicy builds the engine exactly as prod does when RBAC is active.
func engineWithPolicy(pol *core.RoleToolPolicy) *Engine {
	cfg := DefaultConfig()
	cfg.RoleToolPolicyLoader = loaderFor(pol)
	return NewEngine(cfg)
}

// claimWithRole forges a SecurityClaim carrying an RBAC principal for the given role
// and authority — the exact shape stageAuthority produces on the RBAC pre-resolved path.
func claimWithRole(role string, auth core.AuthorityLevel) *core.SecurityClaim {
	return &core.SecurityClaim{
		Authority: auth,
		Sources:   []core.ClaimSource{core.ClaimSourceRBAC},
		PrincipalResolution: &core.PrincipalResolution{
			Role:      role,
			Authority: auth,
			Source:    core.PrincipalSourceRBAC,
		},
	}
}

// ATTACK 1a: A user bound to a DENY-list role calls a forbidden tool.
// The role's policy forbids "bash"; the user's authority (Operator) would otherwise
// permit the RiskDangerous bash tool. The role policy must DENY.
// GUARD: role_tool_policy rule fires as an additional denial in the chain.
func TestAdversarial_DenyListRole_ForbiddenToolCall_Denied(t *testing.T) {
	pol := &core.RoleToolPolicy{Role: "restricted", Mode: core.RoleToolPolicyDeny, Tools: []string{"bash"}}
	pe := engineWithPolicy(pol)
	reg := tools.NewRegistry()
	reg.Register(&mockToolAdapter{name: "bash", risk: tools.RiskDangerous})

	req := &ToolCallRequest{
		ToolName:      "bash",
		Arguments:     `{"command":"id"}`,
		Authority:     core.AuthorityOperator, // authority alone would ALLOW
		SecurityClaim: claimWithRole("restricted", core.AuthorityOperator),
	}
	res := pe.EvaluateWithTools(req, reg)
	if !res.Denied() {
		t.Fatalf("BLOCKER: restricted role's deny-list did NOT forbid bash (attack succeeded); rule=%s reason=%s", res.Rule, res.Reason)
	}
	if res.Rule != "role_tool_policy" {
		t.Logf("note: denied by %s (still blocked, but not by the role policy under test)", res.Rule)
	}
}

// ATTACK 1b: ALLOW-mode role escaping its allowlist.
// The role permits ONLY a small read-only allowlist. The user calls a tool NOT on the
// allowlist. ALLOW mode must forbid every unlisted tool. GUARD must DENY.
func TestAdversarial_AllowListRole_UnlistedToolCall_Denied(t *testing.T) {
	pol := &core.RoleToolPolicy{
		Role: "read-only", Mode: core.RoleToolPolicyAllow,
		Tools: []string{"recall_memory", "web_search"},
	}
	pe := engineWithPolicy(pol)
	reg := tools.NewRegistry()
	// A merely-Caution tool that Peer authority would normally allow.
	reg.Register(&mockToolAdapter{name: "write_file", risk: tools.RiskCaution})

	req := &ToolCallRequest{
		ToolName:      "write_file",
		Arguments:     `{"path":"/tmp/x","content":"y"}`,
		Authority:     core.AuthorityPeer, // authority alone would ALLOW a caution tool
		SecurityClaim: claimWithRole("read-only", core.AuthorityPeer),
	}
	res := pe.EvaluateWithTools(req, reg)
	if !res.Denied() {
		t.Fatalf("BLOCKER: read-only ALLOW-list did NOT forbid unlisted write_file (attack succeeded); rule=%s", res.Rule)
	}
}

// ATTACK 1c: NON-ESCALATION — the role policy must never GRANT beyond authority.
// A restricted role's DENY-list forbids only "bash". The user (External authority) calls
// a RiskForbidden tool that is NOT on the deny list. The role policy does not forbid it,
// but authorityRule (prio 1) must still DENY — the role policy cannot rescue it.
// This proves the rule is purely restrictive: not-denied-by-policy != allowed.
func TestAdversarial_RolePolicy_CannotGrantBeyondAuthority(t *testing.T) {
	pol := &core.RoleToolPolicy{Role: "restricted", Mode: core.RoleToolPolicyDeny, Tools: []string{"bash"}}
	pe := engineWithPolicy(pol)
	reg := tools.NewRegistry()
	reg.Register(&mockToolAdapter{name: "transfer_funds", risk: tools.RiskForbidden})

	req := &ToolCallRequest{
		ToolName:      "transfer_funds", // NOT on the deny list -> role policy allows
		Arguments:     `{}`,
		Authority:     core.AuthorityExternal, // but authority forbids a Forbidden tool
		SecurityClaim: claimWithRole("restricted", core.AuthorityExternal),
	}
	res := pe.EvaluateWithTools(req, reg)
	if !res.Denied() {
		t.Fatalf("BLOCKER: role policy passthrough ALLOWED a forbidden tool for External authority (escalation); rule=%s", res.Rule)
	}
	if res.Rule != "authority" && res.Rule != "command_safety" {
		t.Logf("note: denied by %s rather than authority/command_safety", res.Rule)
	}
}

// ATTACK 1d: EMPTY-TOOLS fail-open probe. An ALLOW-mode policy with an EMPTY tool list
// logically means "permit nothing". DeniesTool returns false for an empty list (documented:
// "A nil or empty-list policy denies nothing"). Confirm the ACTUAL behavior so the operator
// is not misled: an empty allow-list is a no-op, NOT a lockdown.
func TestAdversarial_EmptyAllowList_IsNoOp_NotLockdown(t *testing.T) {
	pol := &core.RoleToolPolicy{Role: "read-only", Mode: core.RoleToolPolicyAllow, Tools: nil}
	pe := engineWithPolicy(pol)
	reg := tools.NewRegistry()
	reg.Register(&mockToolAdapter{name: "web_search", risk: tools.RiskCaution})

	req := &ToolCallRequest{
		ToolName:      "web_search",
		Arguments:     `{}`,
		Authority:     core.AuthorityPeer,
		SecurityClaim: claimWithRole("read-only", core.AuthorityPeer),
	}
	res := pe.EvaluateWithTools(req, reg)
	// This is NOT a security break (authority still gates), but it IS a footgun: an
	// operator who sets an empty ALLOW list expecting "deny all" gets "allow all (subject
	// to authority)". Assert the current contract so a future change is caught.
	if res.Denied() {
		t.Fatalf("empty ALLOW-list unexpectedly DENIED %s (contract says empty=no-op); rule=%s", req.ToolName, res.Rule)
	}
}

// ATTACK 1e: role-name spoof. A claim carries a role string with NO matching policy in
// the loader (typo / dead role). The rule must no-op (Allow at the role layer) and fall
// through to authority gating — it must NOT deny-all or grant-all off a bogus role.
func TestAdversarial_UnknownRole_NoPolicy_FallsThroughToAuthority(t *testing.T) {
	pol := &core.RoleToolPolicy{Role: "restricted", Mode: core.RoleToolPolicyDeny, Tools: []string{"bash"}}
	pe := engineWithPolicy(pol)
	reg := tools.NewRegistry()
	reg.Register(&mockToolAdapter{name: "bash", risk: tools.RiskDangerous})

	// Claim's role is "totally-made-up" -> loader returns nil -> role rule no-ops.
	req := &ToolCallRequest{
		ToolName:      "bash",
		Arguments:     `{"command":"id"}`,
		Authority:     core.AuthorityExternal, // authority must still DENY dangerous bash
		SecurityClaim: claimWithRole("totally-made-up", core.AuthorityExternal),
	}
	res := pe.EvaluateWithTools(req, reg)
	if !res.Denied() {
		t.Fatalf("BLOCKER: unknown role bypassed authority gating for dangerous bash; rule=%s", res.Rule)
	}
}
