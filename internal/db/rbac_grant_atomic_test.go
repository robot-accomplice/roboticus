package db

import (
	"context"
	"path/filepath"
	"testing"
)

// GrantRoleAtomic must (1) create user+binding+role on a fresh grant and (2) REUSE
// an existing binding on a re-grant — updating the role in place, creating NO new
// rbac_users row. This is the inverse of the orphan defect RCA reproduced RED (the
// old non-atomic grantRole left an orphan rbac_users on a binding UNIQUE collision).
func TestGrantRoleAtomic_ReusesBindingNoOrphan(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "rbac.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	repo := NewRBACRepository(store)

	if err := repo.GrantRoleAtomic(ctx, "telegram", "alice", "peer", "op:1"); err != nil {
		t.Fatalf("fresh grant: %v", err)
	}
	if n := rbacCount(t, store, "SELECT COUNT(*) FROM rbac_users"); n != 1 {
		t.Fatalf("after fresh grant rbac_users=%d, want 1", n)
	}
	if r := rbacRoleOf(t, store, "telegram", "alice"); r != "peer" {
		t.Fatalf("role=%q, want peer", r)
	}

	// Re-grant SAME sender, different role: reuse the user (NO orphan) + update role.
	if err := repo.GrantRoleAtomic(ctx, "telegram", "alice", "operator", "op:1"); err != nil {
		t.Fatalf("re-grant: %v", err)
	}
	if n := rbacCount(t, store, "SELECT COUNT(*) FROM rbac_users"); n != 1 {
		t.Fatalf("re-grant created an ORPHAN: rbac_users=%d, want 1 (reuse)", n)
	}
	if n := rbacCount(t, store, "SELECT COUNT(*) FROM rbac_identity_bindings"); n != 1 {
		t.Fatalf("rbac_identity_bindings=%d, want 1", n)
	}
	if r := rbacRoleOf(t, store, "telegram", "alice"); r != "operator" {
		t.Fatalf("re-grant role=%q, want operator", r)
	}
}

func rbacCount(t *testing.T, store *Store, q string) int {
	t.Helper()
	var n int
	if err := store.QueryRowContext(context.Background(), q).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", q, err)
	}
	return n
}

func rbacRoleOf(t *testing.T, store *Store, channel, sender string) string {
	t.Helper()
	var role string
	err := store.QueryRowContext(context.Background(),
		`SELECT ra.role FROM rbac_role_assignments ra
		   JOIN rbac_identity_bindings b ON b.user_id = ra.user_id
		  WHERE b.channel = ? AND b.sender_id = ?`, channel, sender).Scan(&role)
	if err != nil {
		t.Fatalf("role lookup: %v", err)
	}
	return role
}
