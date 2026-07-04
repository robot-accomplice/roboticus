package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"roboticus/internal/core"
)

// RBAC audit action names recorded in rbac_audit_events.action. Centralized so
// the audit query side and the write side cannot drift.
const (
	rbacAuditCreateUser          = "create_user"
	rbacAuditRemoveUser          = "remove_user"
	rbacAuditBindSender          = "bind_sender"
	rbacAuditUnbindSender        = "unbind_sender"
	rbacAuditSetRole             = "set_role"
	rbacAuditSetRoleToolPolicy   = "set_role_tool_policy"
	rbacAuditClearRoleToolPolicy = "clear_role_tool_policy"
	rbacAuditAdmitChat           = "admit_chat"
	rbacAuditRevokeChat          = "revoke_chat"
)

// rbacWrite runs fn against the serialized writer in a single transaction when
// the repo holds a *Store, so a mutation and its audit row commit atomically.
// When the Querier is already a transaction (or other non-Store Querier) the
// caller owns atomicity and fn runs directly through it — mirroring the
// SessionRepository.DeleteSession pattern. Writes are tagged DBWriterHygiene so
// these (rare, operator-driven) writes yield to the inference/startup path at
// the single serialized writer.
func (r *RBACRepository) rbacWrite(ctx context.Context, fn func(q Querier) error) error {
	ctx = core.WithDBWriter(ctx, core.DBWriterHygiene)
	if store, ok := r.q.(*Store); ok {
		return store.InTx(ctx, func(tx *sql.Tx) error {
			return fn(tx)
		})
	}
	return fn(r.q)
}

// appendAudit writes one rbac_audit_events row through the given Querier. Called
// inside rbacWrite so the audit row shares the mutation's transaction.
func appendAudit(ctx context.Context, q Querier, action, userID, field, oldValue, newValue, actor string) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO rbac_audit_events (id, action, user_id, field, old_value, new_value, actor)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		NewID(), action, nullIfEmpty(userID), nullIfEmpty(field), nullIfEmpty(oldValue), nullIfEmpty(newValue), nullIfEmpty(actor))
	return err
}

// CreateUser inserts a new RBAC user and returns its id. actor is recorded in
// the audit trail (the principal who performed the action; may be empty).
func (r *RBACRepository) CreateUser(ctx context.Context, name, actor string) (string, error) {
	id := NewID()
	err := r.rbacWrite(ctx, func(q Querier) error {
		if _, err := q.ExecContext(ctx,
			`INSERT INTO rbac_users (id, name) VALUES (?, ?)`, id, name); err != nil {
			return err
		}
		return appendAudit(ctx, q, rbacAuditCreateUser, id, "name", "", name, actor)
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// RemoveUser deletes an RBAC user. Its identity bindings and role assignment
// cascade away via the ON DELETE CASCADE foreign keys.
func (r *RBACRepository) RemoveUser(ctx context.Context, userID, actor string) error {
	return r.rbacWrite(ctx, func(q Querier) error {
		res, err := q.ExecContext(ctx, `DELETE FROM rbac_users WHERE id = ?`, userID)
		if err != nil {
			return err
		}
		// Fail loud on a no-op delete: removing a nonexistent id must not succeed
		// silently AND must not append a false remove_user audit row.
		if n, _ := res.RowsAffected(); n == 0 {
			return core.ErrNotFound
		}
		return appendAudit(ctx, q, rbacAuditRemoveUser, userID, "", "", "", actor)
	})
}

// BindSender attaches a (channel, sender_id) identity binding to a user and
// returns the binding id. The UNIQUE(channel, sender_id) constraint rejects
// binding the same identity to two users.
func (r *RBACRepository) BindSender(ctx context.Context, userID, channel, senderID, actor string) (string, error) {
	id := NewID()
	err := r.rbacWrite(ctx, func(q Querier) error {
		if _, err := q.ExecContext(ctx,
			`INSERT INTO rbac_identity_bindings (id, user_id, channel, sender_id) VALUES (?, ?, ?, ?)`,
			id, userID, channel, senderID); err != nil {
			return err
		}
		return appendAudit(ctx, q, rbacAuditBindSender, userID, "sender_id", "", channel+":"+senderID, actor)
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// UnbindSender removes a (channel, sender_id) identity binding from a user.
func (r *RBACRepository) UnbindSender(ctx context.Context, userID, channel, senderID, actor string) error {
	return r.rbacWrite(ctx, func(q Querier) error {
		if _, err := q.ExecContext(ctx,
			`DELETE FROM rbac_identity_bindings WHERE user_id = ? AND channel = ? AND sender_id = ?`,
			userID, channel, senderID); err != nil {
			return err
		}
		return appendAudit(ctx, q, rbacAuditUnbindSender, userID, "sender_id", channel+":"+senderID, "", actor)
	})
}

// SetRole upserts the user's single role assignment (UNIQUE(user_id) — one role
// per user, approved for Phase 1). The prior role, if any, is recorded as the
// audit row's old_value.
func (r *RBACRepository) SetRole(ctx context.Context, userID, role, actor string) error {
	return r.rbacWrite(ctx, func(q Querier) error {
		var oldRole string
		err := q.QueryRowContext(ctx,
			`SELECT role FROM rbac_role_assignments WHERE user_id = ?`, userID).Scan(&oldRole)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if _, err := q.ExecContext(ctx,
			`INSERT INTO rbac_role_assignments (id, user_id, role) VALUES (?, ?, ?)
			 ON CONFLICT(user_id) DO UPDATE SET role = excluded.role`,
			NewID(), userID, role); err != nil {
			return err
		}
		// Bump the owning user's updated_at so it tracks the last RBAC state change
		// instead of staying frozen at created_at (a staleness trap for anyone
		// reading rbac_users.updated_at via LookupPrincipal).
		if _, err := q.ExecContext(ctx,
			`UPDATE rbac_users SET updated_at = datetime('now') WHERE id = ?`, userID); err != nil {
			return err
		}
		return appendAudit(ctx, q, rbacAuditSetRole, userID, "role", oldRole, role, actor)
	})
}

// GrantRoleAtomic binds (channel, senderID) to a user with the given role in a
// SINGLE transaction. It REUSES an existing identity binding (so a re-grant — or a
// concurrent BindSender that would hit UNIQUE(channel, sender_id) — never leaves an
// orphan rbac_users row, the non-atomic 3-commit defect); only when no binding
// exists does it create the user + binding. Then it upserts the role. Every step
// shares one rbacWrite tx, so the whole grant commits or rolls back as a unit, and
// every audit row carries the operator's actor (Rule 14).
func (r *RBACRepository) GrantRoleAtomic(ctx context.Context, channel, senderID, role, actor string) error {
	return r.rbacWrite(ctx, func(q Querier) error {
		// q is the shared tx (rbacWrite opened it). A repo over q reuses the
		// existing write methods whose own rbacWrite sees a non-*Store Querier and
		// runs in THIS tx (no nesting) — DRY + atomic.
		tr := NewRBACRepository(q)
		var userID string
		err := q.QueryRowContext(ctx,
			`SELECT user_id FROM rbac_identity_bindings WHERE channel = ? AND sender_id = ?`,
			channel, senderID).Scan(&userID)
		switch {
		case err == sql.ErrNoRows:
			// No binding yet: create the user + binding. If BindSender hit a
			// UNIQUE(channel, sender_id) collision it rolls back the CreateUser in
			// this same tx — no orphan rbac_users row (the non-atomic defect).
			if userID, err = tr.CreateUser(ctx, channel+":"+senderID, actor); err != nil {
				return err
			}
			if _, err = tr.BindSender(ctx, userID, channel, senderID, actor); err != nil {
				return err
			}
		case err != nil:
			return err
		}
		// Existing or new user: upsert the role (a re-grant changes it in place).
		return tr.SetRole(ctx, userID, role, actor)
	})
}

// SetRoleToolPolicy upserts the per-role tool policy (mode + tool list) for role. This
// is layered ON TOP of authority gating and is purely restrictive — see
// core.RoleToolPolicy. Recorded in the audit trail (Rule 14).
func (r *RBACRepository) SetRoleToolPolicy(ctx context.Context, role, mode string, tools []string, actor string) error {
	blob, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	toolsJSON := string(blob)
	return r.rbacWrite(ctx, func(q Querier) error {
		var oldVal string
		err := q.QueryRowContext(ctx,
			`SELECT mode || ' ' || tools_json FROM rbac_role_tool_policies WHERE role = ?`, role).Scan(&oldVal)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if _, err := q.ExecContext(ctx,
			`INSERT INTO rbac_role_tool_policies (role, mode, tools_json, updated_at)
			 VALUES (?, ?, ?, datetime('now'))
			 ON CONFLICT(role) DO UPDATE SET mode = excluded.mode, tools_json = excluded.tools_json, updated_at = datetime('now')`,
			role, mode, toolsJSON); err != nil {
			return err
		}
		return appendAudit(ctx, q, rbacAuditSetRoleToolPolicy, "", "role_tool_policy:"+role, oldVal, mode+" "+toolsJSON, actor)
	})
}

// ClearRoleToolPolicy removes any per-role tool policy for role, restoring authority-only
// gating for that role. Idempotent (no row is a no-op success).
func (r *RBACRepository) ClearRoleToolPolicy(ctx context.Context, role, actor string) error {
	return r.rbacWrite(ctx, func(q Querier) error {
		var oldVal string
		err := q.QueryRowContext(ctx,
			`SELECT mode || ' ' || tools_json FROM rbac_role_tool_policies WHERE role = ?`, role).Scan(&oldVal)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx, `DELETE FROM rbac_role_tool_policies WHERE role = ?`, role); err != nil {
			return err
		}
		return appendAudit(ctx, q, rbacAuditClearRoleToolPolicy, "", "role_tool_policy:"+role, oldVal, "", actor)
	})
}

// PresetPolicyOutcome is the result of InstallPresetPolicy, so callers can format an
// accurate operator-facing message without re-deriving what happened.
type PresetPolicyOutcome int

const (
	// PresetPolicyNotAPreset: role is a base RBAC role, not a packaged preset — no tool
	// policy applies (authority gating only).
	PresetPolicyNotAPreset PresetPolicyOutcome = iota
	// PresetPolicyInstalled: the preset's starting tool policy was installed for the role.
	PresetPolicyInstalled
	// PresetPolicyKeptExisting: the role already had a (operator-customized) tool policy,
	// left untouched.
	PresetPolicyKeptExisting
)

// InstallPresetPolicy installs a packaged preset's starting tool policy for its role,
// UNLESS the role already has a policy (then it is kept, never clobbered). It is the
// single home for the "grant a preset, then seed its policy" step shared by the CLI
// (`user grant-preset`), the in-chat /grant handler, and the dashboard RBAC surface —
// so the not-a-preset / install / keep-existing decision lives in exactly one place.
// A base role is a no-op success (PresetPolicyNotAPreset).
func (r *RBACRepository) InstallPresetPolicy(ctx context.Context, role, actor string) (PresetPolicyOutcome, error) {
	preset, ok := core.RolePresetByName(role)
	if !ok {
		return PresetPolicyNotAPreset, nil
	}
	existing, err := r.GetRoleToolPolicy(ctx, preset.Name)
	if err != nil {
		return PresetPolicyNotAPreset, err
	}
	if existing != nil {
		return PresetPolicyKeptExisting, nil
	}
	tp := preset.ToolPolicy()
	if err := r.SetRoleToolPolicy(ctx, preset.Name, tp.Mode, tp.Tools, actor); err != nil {
		return PresetPolicyNotAPreset, err
	}
	return PresetPolicyInstalled, nil
}

// RecordChannelUsername upserts the last-seen (channel, @handle) -> sender_id mapping
// into the passive username directory so an operator can later /grant by @handle. It
// is deliberately NOT audited: this is high-frequency inbound telemetry, not an
// authority change (the grant it later enables IS audited). Case-insensitive: the
// handle is stored lowercased without a leading '@'. Empty channel/username/sender_id
// is a no-op — the daemon only calls this when the inbound message carried a handle.
func (r *RBACRepository) RecordChannelUsername(ctx context.Context, channel, username, senderID string) error {
	username = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(username), "@"))
	if channel == "" || username == "" || senderID == "" {
		return nil
	}
	return r.rbacWrite(ctx, func(q Querier) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO rbac_channel_usernames (channel, username, sender_id, updated_at)
			 VALUES (?, ?, ?, datetime('now'))
			 ON CONFLICT(channel, username) DO UPDATE SET sender_id = excluded.sender_id, updated_at = datetime('now')`,
			channel, username, senderID)
		return err
	})
}
