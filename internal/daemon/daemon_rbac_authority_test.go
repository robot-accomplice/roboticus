package daemon

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/testutil"
)

// rbacPreResolvedAuthority is security-critical: it pre-resolves a turn's authority
// from a managed identity binding. It MUST fail safe — only ever ADD a resolution,
// never escalate or block on absence/error — and derive authority solely from the
// code-defined RoleToAuthority mapping (an unassigned role can never be promoted).
func TestRBACPreResolvedAuthority(t *testing.T) {
	ctx := context.Background()
	store := testutil.TempStore(t)
	repo := db.NewRBACRepository(store)

	// Nil store -> fall back to the config-based path.
	if got := rbacPreResolvedAuthority(ctx, nil, "telegram", "555"); got != nil {
		t.Fatalf("nil store must fall back (nil), got %v", *got)
	}
	// No binding -> fall back (the default everywhere until an operator binds a sender).
	if got := rbacPreResolvedAuthority(ctx, store, "telegram", "555"); got != nil {
		t.Fatalf("unbound sender must fall back (nil), got %v", *got)
	}

	// Bound to an operator-role user -> operator authority.
	userID, err := repo.CreateUser(ctx, "Jon", "operator-cli")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := repo.BindSender(ctx, userID, "telegram", "555", "operator-cli"); err != nil {
		t.Fatalf("BindSender: %v", err)
	}
	if err := repo.SetRole(ctx, userID, core.RoleOperator, "operator-cli"); err != nil {
		t.Fatalf("SetRole: %v", err)
	}
	if got := rbacPreResolvedAuthority(ctx, store, "telegram", "555"); got == nil || *got != core.AuthorityOperator {
		t.Fatalf("bound operator -> %v, want AuthorityOperator", got)
	}

	// A bound user with NO role floors at External — never silently promoted.
	uid2, err := repo.CreateUser(ctx, "Guest", "operator-cli")
	if err != nil {
		t.Fatalf("CreateUser(2): %v", err)
	}
	if _, err := repo.BindSender(ctx, uid2, "telegram", "999", "operator-cli"); err != nil {
		t.Fatalf("BindSender(2): %v", err)
	}
	if got := rbacPreResolvedAuthority(ctx, store, "telegram", "999"); got == nil || *got != core.AuthorityExternal {
		t.Fatalf("bound no-role -> %v, want AuthorityExternal", got)
	}
}
