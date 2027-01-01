package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/db"
)

func TestScopesFrom_NoConstraintsMeansNoFilterAndUnchangedCtx(t *testing.T) {
	ctx := context.Background()
	if got := WithScopes(ctx); got != ctx {
		t.Fatal("WithScopes with no constraints must return ctx unchanged")
	}
	if ScopesFrom(ctx) != nil || len(ScopeFiltersFrom(ctx)) != 0 {
		t.Fatal("a plain ctx carries no constraints")
	}
	sql, args := scopeClause(ctx, "episodic_memory", "e")
	if sql != "" || len(args) != 0 {
		t.Fatalf("no constraints must add no SQL (retrieval byte-for-byte unchanged), got %q %v", sql, args)
	}
}

func TestWithScopes_SplitsFilterFromBoostAndAccumulates(t *testing.T) {
	ctx := WithScopes(context.Background(),
		ScopeConstraint{Scope: db.Scope{Kind: "principal", ID: "a"}, Mode: ScopeFilter})
	ctx = WithScopes(ctx,
		ScopeConstraint{Scope: db.Scope{Kind: "project", ID: "p"}, Mode: ScopeBoost})
	if f := ScopeFiltersFrom(ctx); len(f) != 1 || f[0].Kind != "principal" {
		t.Fatalf("filters = %v", f)
	}
	if b := scopeBoostsFrom(ctx); len(b) != 1 || b[0].Kind != "project" {
		t.Fatalf("boosts = %v", b)
	}
	sql, args := scopeClause(ctx, "semantic_memory", "sm")
	// A boost must never reach SQL: only filters restrict rows.
	if strings.Count(sql, "EXISTS") != 1 || len(args) != 3 || !strings.Contains(sql, "sm.id") {
		t.Fatalf("clause %q args %v", sql, args)
	}
}
