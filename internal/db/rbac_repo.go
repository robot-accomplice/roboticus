package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"roboticus/internal/core"
)

// GetRoleToolPolicy returns the per-role tool policy for role, or nil if the role has
// no policy (no per-role restriction — authority gating alone applies).
func (r *RBACRepository) GetRoleToolPolicy(ctx context.Context, role string) (*core.RoleToolPolicy, error) {
	var mode, toolsJSON string
	err := r.q.QueryRowContext(ctx,
		`SELECT mode, tools_json FROM rbac_role_tool_policies WHERE role = ?`, role).Scan(&mode, &toolsJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var tools []string
	if err := json.Unmarshal([]byte(toolsJSON), &tools); err != nil {
		return nil, err
	}
	return &core.RoleToolPolicy{Role: role, Mode: mode, Tools: tools}, nil
}

// ListRoleToolPolicies returns every stored per-role tool policy, ordered by role, so
// a management surface can show all customized role policies in one read (rather than
// probing GetRoleToolPolicy per role). Roles with no stored policy are simply absent —
// authority gating alone applies to them.
func (r *RBACRepository) ListRoleToolPolicies(ctx context.Context) ([]core.RoleToolPolicy, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT role, mode, tools_json FROM rbac_role_tool_policies ORDER BY role`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var policies []core.RoleToolPolicy
	for rows.Next() {
		var role, mode, toolsJSON string
		if err := rows.Scan(&role, &mode, &toolsJSON); err != nil {
			return nil, err
		}
		var tools []string
		if err := json.Unmarshal([]byte(toolsJSON), &tools); err != nil {
			return nil, err
		}
		policies = append(policies, core.RoleToolPolicy{Role: role, Mode: mode, Tools: tools})
	}
	return policies, rows.Err()
}

// LookupSenderIDByUsername resolves a channel @handle to the sender id last seen
// for it in the passive username directory (populated on inbound; see
// RecordChannelUsername). username is matched case-insensitively without a leading
// '@'. Returns "" (and a nil error) when the handle has not been seen on the
// channel — the caller surfaces an explicit "haven't seen that user" refusal rather
// than granting to an unknown target. This directory is NOT an authority record;
// the audited RBAC tables remain the source of truth for who holds what role.
func (r *RBACRepository) LookupSenderIDByUsername(ctx context.Context, channel, username string) (string, error) {
	username = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(username), "@"))
	if username == "" {
		return "", nil
	}
	var senderID string
	err := r.q.QueryRowContext(ctx,
		`SELECT sender_id FROM rbac_channel_usernames WHERE channel = ? AND username = ?`,
		channel, username).Scan(&senderID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return senderID, nil
}

// RBACRepository persists and resolves RBAC users, identity bindings, and role
// assignments. Phase 1 wires the schema, the repo API, and the resolution path;
// the daemon lookup and config seeding are Phase 2, so nothing here changes
// runtime authority resolution yet.
//
// Every write also appends an rbac_audit_events row (Rule 14: autonomous/
// identity actions carry an audit trail). Transactional writes run through the
// serialized writer (InTx) so the mutation and its audit row commit atomically.
type RBACRepository struct {
	q Querier
}

// NewRBACRepository creates an RBAC repository over the given Querier.
func NewRBACRepository(q Querier) *RBACRepository {
	return &RBACRepository{q: q}
}

// RBACUser is a stored RBAC user with its resolved role (empty if unassigned).
type RBACUser struct {
	ID        string
	Name      string
	Role      string
	CreatedAt string
	UpdatedAt string
}

// RBACBinding is a stored identity binding (a channel/sender_id pair owned by a user).
type RBACBinding struct {
	ID        string
	UserID    string
	Channel   string
	SenderID  string
	CreatedAt string
}

// LookupPrincipal resolves a (channel, sender_id) pair to an RBAC principal by
// joining the identity binding to its user and (optional) role assignment. It
// returns nil (and a nil error) when no binding exists for the pair — the
// caller treats a nil resolution as "fall back to the existing config-based
// authority path", which is the Phase 1 default everywhere.
//
// Authority is derived from the stored role via the single code-defined
// core.RoleToAuthority mapping, so a stored role can never be silently promoted
// past the level the pipeline gates on. A binding with no role assignment
// resolves to RoleExternal -> AuthorityExternal.
func (r *RBACRepository) LookupPrincipal(ctx context.Context, channel, senderID string) (*core.PrincipalResolution, error) {
	var (
		userID   string
		userName string
		role     sql.NullString
	)
	err := r.q.QueryRowContext(ctx,
		`SELECT u.id, u.name, ra.role
		   FROM rbac_identity_bindings b
		   JOIN rbac_users u ON u.id = b.user_id
		   LEFT JOIN rbac_role_assignments ra ON ra.user_id = u.id
		  WHERE b.channel = ? AND b.sender_id = ?`,
		channel, senderID,
	).Scan(&userID, &userName, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	resolvedRole := role.String
	if !role.Valid || resolvedRole == "" {
		resolvedRole = core.RoleExternal
	}
	return &core.PrincipalResolution{
		UserID:    userID,
		UserName:  userName,
		Role:      resolvedRole,
		Authority: core.RoleToAuthority(resolvedRole),
		Source:    core.PrincipalSourceRBAC,
	}, nil
}

// ListUsers returns all RBAC users with their resolved role (empty if unassigned),
// ordered by name.
func (r *RBACRepository) ListUsers(ctx context.Context) ([]RBACUser, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT u.id, u.name, COALESCE(ra.role, ''), u.created_at, u.updated_at
		   FROM rbac_users u
		   LEFT JOIN rbac_role_assignments ra ON ra.user_id = u.id
		  ORDER BY u.name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var users []RBACUser
	for rows.Next() {
		var u RBACUser
		if err := rows.Scan(&u.ID, &u.Name, &u.Role, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// ShowUser returns a single user (with role) plus its identity bindings. The
// found bool is false when no user has the given id.
func (r *RBACRepository) ShowUser(ctx context.Context, userID string) (RBACUser, []RBACBinding, bool, error) {
	var u RBACUser
	err := r.q.QueryRowContext(ctx,
		`SELECT u.id, u.name, COALESCE(ra.role, ''), u.created_at, u.updated_at
		   FROM rbac_users u
		   LEFT JOIN rbac_role_assignments ra ON ra.user_id = u.id
		  WHERE u.id = ?`,
		userID,
	).Scan(&u.ID, &u.Name, &u.Role, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return RBACUser{}, nil, false, nil
	}
	if err != nil {
		return RBACUser{}, nil, false, err
	}

	rows, err := r.q.QueryContext(ctx,
		`SELECT id, user_id, channel, sender_id, created_at
		   FROM rbac_identity_bindings WHERE user_id = ? ORDER BY created_at`,
		userID)
	if err != nil {
		return RBACUser{}, nil, false, err
	}
	defer func() { _ = rows.Close() }()

	var bindings []RBACBinding
	for rows.Next() {
		var b RBACBinding
		if err := rows.Scan(&b.ID, &b.UserID, &b.Channel, &b.SenderID, &b.CreatedAt); err != nil {
			return RBACUser{}, nil, false, err
		}
		bindings = append(bindings, b)
	}
	return u, bindings, true, rows.Err()
}
