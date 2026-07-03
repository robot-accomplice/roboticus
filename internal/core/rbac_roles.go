package core

// RBAC role names. Phase 1 uses coarse roles (operator/peer/external) that map
// directly onto the existing 4-level AuthorityLevel scalar. The role->authority
// mapping is intentionally code-defined (RoleToAuthority below) rather than
// config-driven: it is the single, fixed translation from a stored role string
// to the trust level the pipeline already enforces.
const (
	RoleOperator = "operator"
	RolePeer     = "peer"
	RoleExternal = "external"
)

// RoleToAuthority maps a stored RBAC role string to its AuthorityLevel.
//
// This is the ONLY role->authority mapping in the system. It is coarse by
// design (Phase 1): operator -> AuthorityOperator, peer -> AuthorityPeer, and
// anything else (including RoleExternal, the empty string, or an unrecognized
// role) -> AuthorityExternal. Keeping it in code, not config, means a stored
// role can never be silently promoted past the authority the pipeline gates on.
func RoleToAuthority(role string) AuthorityLevel {
	switch role {
	case RoleOperator:
		return AuthorityOperator
	case RolePeer:
		return AuthorityPeer
	case RoleExternal:
		return AuthorityExternal
	}
	// Packaged preset roles (assistant/read-only/…) carry a code-defined authority
	// (RolePresetByName is a code registry, never config/DB — same non-escalation
	// invariant as above). An unknown role still floors at external.
	if p, ok := RolePresetByName(role); ok {
		return p.Authority
	}
	return AuthorityExternal
}

// IsGrantableRole reports whether role is a real grant target: a base RBAC role
// (operator/peer/external) or a packaged preset. Unlike RoleToAuthority — which
// FLOORS an unknown role at External so resolution never fails — this REJECTS
// unknowns, so a grant surface can refuse a typo instead of silently binding a dead
// role string. It is the single validity check shared by the CLI, the in-chat /grant
// parser, and the dashboard RBAC surface.
func IsGrantableRole(role string) bool {
	switch role {
	case RoleOperator, RolePeer, RoleExternal:
		return true
	}
	_, ok := RolePresetByName(role)
	return ok
}

// PrincipalSource identifies how a PrincipalResolution was produced.
type PrincipalSource int

const (
	// PrincipalSourceNone means no principal was resolved (no identity binding).
	PrincipalSourceNone PrincipalSource = iota
	// PrincipalSourceRBAC means the principal was resolved from the RBAC tables
	// (an identity binding joined to its user and role assignment).
	PrincipalSourceRBAC
)

func (p PrincipalSource) String() string {
	switch p {
	case PrincipalSourceRBAC:
		return "rbac"
	default:
		return "none"
	}
}

// PrincipalResolution is the result of resolving a (channel, sender_id) pair to
// an RBAC principal. It lives in core (not db) so SecurityClaim can reference it
// without core importing db — the db RBAC repo returns this core type.
//
// Authority is derived from Role via RoleToAuthority at resolution time, so the
// single code-defined mapping governs the trust level the pipeline enforces.
type PrincipalResolution struct {
	UserID    string
	UserName  string
	Role      string
	Authority AuthorityLevel
	Source    PrincipalSource
}
