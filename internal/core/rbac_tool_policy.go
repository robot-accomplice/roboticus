package core

// Per-role tool policy: which tools the agent may call on behalf of a bound user of a
// given RBAC role. This is layered ON TOP of authority-level gating and is purely
// RESTRICTIVE — it can only forbid tools a role would otherwise be allowed, never grant
// one its authority level denies. An absent/empty policy means no per-role restriction
// (authority gating alone applies).

// RoleToolPolicy modes.
const (
	// RoleToolPolicyDeny: the listed tools are forbidden; every other tool is allowed.
	RoleToolPolicyDeny = "deny"
	// RoleToolPolicyAllow: ONLY the listed tools are allowed; every other tool is forbidden.
	RoleToolPolicyAllow = "allow"
)

// RoleToolPolicy is a role's tool allow/deny list.
type RoleToolPolicy struct {
	Role  string   `json:"role"`
	Mode  string   `json:"mode"`  // RoleToolPolicyDeny | RoleToolPolicyAllow
	Tools []string `json:"tools"` // tool names the mode applies to
}

// DeniesTool reports whether this policy forbids the named tool. A nil policy (no
// policy set) denies nothing — authority gating only. For an EMPTY tool list the
// behavior is mode-dependent and fail-SAFE: an empty deny-list forbids nothing, but
// an empty ALLOW-list permits nothing (its documented "ONLY the listed tools are
// allowed" contract with an empty list), so it denies every tool rather than silently
// allowing all — an operator who lands an empty allow-list gets a lockdown, not a
// no-op. An unrecognized mode is treated as deny-list (the list itself is the
// operator's explicit restriction).
func (p *RoleToolPolicy) DeniesTool(tool string) bool {
	if p == nil {
		return false
	}
	if len(p.Tools) == 0 {
		return p.Mode == RoleToolPolicyAllow
	}
	inList := false
	for _, t := range p.Tools {
		if t == tool {
			inList = true
			break
		}
	}
	if p.Mode == RoleToolPolicyAllow {
		return !inList // only the listed tools are permitted
	}
	return inList // deny-list (default): the listed tools are forbidden
}

// ValidRoleToolPolicyMode reports whether mode is a recognized RoleToolPolicy mode.
func ValidRoleToolPolicyMode(mode string) bool {
	return mode == RoleToolPolicyDeny || mode == RoleToolPolicyAllow
}
