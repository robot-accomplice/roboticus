package db

import (
	"context"
	"testing"

	"roboticus/internal/core"
)

func TestRBACRepository_RoundTrip(t *testing.T) {
	store := testTempStore(t)
	repo := NewRBACRepository(store)
	ctx := context.Background()

	// No binding yet → nil resolution, no error (the "fall back to config path" signal).
	res, err := repo.LookupPrincipal(ctx, "telegram", "555")
	if err != nil {
		t.Fatalf("LookupPrincipal (empty): %v", err)
	}
	if res != nil {
		t.Fatalf("expected nil resolution for unbound sender, got %+v", res)
	}

	userID, err := repo.CreateUser(ctx, "Jon", "operator-cli")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if userID == "" {
		t.Fatal("CreateUser returned empty id")
	}

	if _, err := repo.BindSender(ctx, userID, "telegram", "555", "operator-cli"); err != nil {
		t.Fatalf("BindSender: %v", err)
	}

	// Bound but no role → resolves to external authority (RoleToAuthority default).
	res, err = repo.LookupPrincipal(ctx, "telegram", "555")
	if err != nil {
		t.Fatalf("LookupPrincipal (no role): %v", err)
	}
	if res == nil {
		t.Fatal("expected resolution after binding, got nil")
	}
	if res.UserID != userID || res.UserName != "Jon" {
		t.Fatalf("resolution user = %q/%q, want %q/Jon", res.UserID, res.UserName, userID)
	}
	if res.Role != core.RoleExternal || res.Authority != core.AuthorityExternal {
		t.Fatalf("unassigned binding resolved to %q/%v, want external/External", res.Role, res.Authority)
	}
	if res.Source != core.PrincipalSourceRBAC {
		t.Fatalf("source = %v, want rbac", res.Source)
	}

	// Assign operator role → authority follows the code-defined mapping.
	if err := repo.SetRole(ctx, userID, core.RoleOperator, "operator-cli"); err != nil {
		t.Fatalf("SetRole: %v", err)
	}
	res, err = repo.LookupPrincipal(ctx, "telegram", "555")
	if err != nil {
		t.Fatalf("LookupPrincipal (operator): %v", err)
	}
	if res.Role != core.RoleOperator || res.Authority != core.AuthorityOperator {
		t.Fatalf("operator binding resolved to %q/%v, want operator/Operator", res.Role, res.Authority)
	}

	// Re-assign (single role per user) → upsert, not a second row.
	if err := repo.SetRole(ctx, userID, core.RolePeer, "operator-cli"); err != nil {
		t.Fatalf("SetRole (reassign): %v", err)
	}
	res, _ = repo.LookupPrincipal(ctx, "telegram", "555")
	if res.Role != core.RolePeer || res.Authority != core.AuthorityPeer {
		t.Fatalf("reassigned role = %q/%v, want peer/Peer", res.Role, res.Authority)
	}

	// ShowUser returns the user, role, and its bindings.
	u, bindings, found, err := repo.ShowUser(ctx, userID)
	if err != nil || !found {
		t.Fatalf("ShowUser: found=%v err=%v", found, err)
	}
	if u.Role != core.RolePeer {
		t.Fatalf("ShowUser role = %q, want peer", u.Role)
	}
	if len(bindings) != 1 || bindings[0].SenderID != "555" {
		t.Fatalf("ShowUser bindings = %+v, want one with sender 555", bindings)
	}

	// ListUsers reflects the single user with its role.
	users, err := repo.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(users) != 1 || users[0].Name != "Jon" || users[0].Role != core.RolePeer {
		t.Fatalf("ListUsers = %+v, want one Jon/peer", users)
	}

	// Unbind → lookup returns nil again.
	if err := repo.UnbindSender(ctx, userID, "telegram", "555", "operator-cli"); err != nil {
		t.Fatalf("UnbindSender: %v", err)
	}
	res, _ = repo.LookupPrincipal(ctx, "telegram", "555")
	if res != nil {
		t.Fatalf("expected nil resolution after unbind, got %+v", res)
	}
}

func TestRBACRepository_RemoveUserCascades(t *testing.T) {
	store := testTempStore(t)
	repo := NewRBACRepository(store)
	ctx := context.Background()

	userID, err := repo.CreateUser(ctx, "Temp", "operator-cli")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := repo.BindSender(ctx, userID, "discord", "abc", "operator-cli"); err != nil {
		t.Fatalf("BindSender: %v", err)
	}
	if err := repo.SetRole(ctx, userID, core.RoleOperator, "operator-cli"); err != nil {
		t.Fatalf("SetRole: %v", err)
	}

	if err := repo.RemoveUser(ctx, userID, "operator-cli"); err != nil {
		t.Fatalf("RemoveUser: %v", err)
	}

	// Binding and role assignment cascade away → lookup is nil and no rows remain.
	res, err := repo.LookupPrincipal(ctx, "discord", "abc")
	if err != nil {
		t.Fatalf("LookupPrincipal after remove: %v", err)
	}
	if res != nil {
		t.Fatalf("expected nil resolution after user removal, got %+v", res)
	}
	var bindingCount, roleCount int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM rbac_identity_bindings WHERE user_id = ?`, userID).Scan(&bindingCount); err != nil {
		t.Fatalf("count bindings: %v", err)
	}
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM rbac_role_assignments WHERE user_id = ?`, userID).Scan(&roleCount); err != nil {
		t.Fatalf("count roles: %v", err)
	}
	if bindingCount != 0 || roleCount != 0 {
		t.Fatalf("cascade left rows: bindings=%d roles=%d", bindingCount, roleCount)
	}
}

func TestRBACRepository_WritesAreAudited(t *testing.T) {
	store := testTempStore(t)
	repo := NewRBACRepository(store)
	ctx := context.Background()

	userID, err := repo.CreateUser(ctx, "Audited", "operator-cli")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := repo.BindSender(ctx, userID, "signal", "+100", "operator-cli"); err != nil {
		t.Fatalf("BindSender: %v", err)
	}
	if err := repo.SetRole(ctx, userID, core.RoleOperator, "operator-cli"); err != nil {
		t.Fatalf("SetRole: %v", err)
	}

	// One audit row per write (create_user, bind_sender, set_role) — Rule 14.
	var auditCount int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM rbac_audit_events WHERE user_id = ?`, userID).Scan(&auditCount); err != nil {
		t.Fatalf("count audit: %v", err)
	}
	if auditCount != 3 {
		t.Fatalf("audit rows = %d, want 3 (create+bind+set_role)", auditCount)
	}

	// set_role audit captures the new value and actor.
	var action, newValue, actor string
	if err := store.QueryRowContext(ctx,
		`SELECT action, new_value, actor FROM rbac_audit_events WHERE user_id = ? AND action = 'set_role'`,
		userID).Scan(&action, &newValue, &actor); err != nil {
		t.Fatalf("read set_role audit: %v", err)
	}
	if newValue != core.RoleOperator || actor != "operator-cli" {
		t.Fatalf("set_role audit new_value=%q actor=%q, want operator/operator-cli", newValue, actor)
	}
}
