package policy

import (
	"fmt"

	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// RoleToolPolicyLoader returns the per-role tool policy for an RBAC role string, or nil
// if the role has no policy. Injected at engine construction (the daemon closes over the
// RBAC repo); nil in contexts without RBAC.
type RoleToolPolicyLoader func(role string) *core.RoleToolPolicy

// roleToolPolicyRule denies a tool call the bound user's RBAC role forbids. It is purely
// RESTRICTIVE: one rule in a first-denial-wins chain, so it can only ADD a denial on top
// of authority gating, never grant a tool the caller's authority level would deny. When
// the request carries no RBAC-resolved role, or the role has no policy, it is a no-op.
type roleToolPolicyRule struct {
	load RoleToolPolicyLoader
}

func (r *roleToolPolicyRule) Name() string  { return "role_tool_policy" }
func (r *roleToolPolicyRule) Priority() int { return 15 }

func (r *roleToolPolicyRule) Evaluate(req *ToolCallRequest, _ *tools.Registry) DecisionResult {
	if r.load == nil || req == nil || req.SecurityClaim == nil {
		return Allow()
	}
	pr := req.SecurityClaim.PrincipalResolution
	if pr == nil || pr.Role == "" {
		return Allow()
	}
	pol := r.load(pr.Role)
	if pol == nil || !pol.DeniesTool(req.ToolName) {
		return Allow()
	}
	return Deny("role_tool_policy",
		fmt.Sprintf("tool %q is not permitted for role %q by its role tool policy", req.ToolName, pr.Role))
}
