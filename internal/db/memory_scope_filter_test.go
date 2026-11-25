package db

import (
	"context"
	"strings"
	"testing"
)

func TestScopeFilterClause_NoFiltersIsEmpty(t *testing.T) {
	sql, args := ScopeFilterClause("episodic_memory", "e.id", nil)
	if sql != "" || len(args) != 0 {
		t.Fatalf("no filters must add nothing (byte-for-byte unchanged queries), got %q %v", sql, args)
	}
}

func TestScopeFilterClause_OneExistsPerFilterAnded(t *testing.T) {
	sql, args := ScopeFilterClause("episodic_memory", "e.id", []Scope{{Kind: "principal", ID: "a"}, {Kind: "project", ID: "p"}})
	if got := strings.Count(sql, "EXISTS (SELECT 1 FROM memory_scope"); got != 2 {
		t.Fatalf("want 2 EXISTS, got %d in %q", got, sql)
	}
	if !strings.HasPrefix(sql, " AND ") {
		t.Fatalf("fragment must be appendable to a WHERE: %q", sql)
	}
	want := []any{"episodic_memory", "principal", "a", "episodic_memory", "project", "p"}
	if len(args) != len(want) {
		t.Fatalf("args = %v, want %v", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("args[%d] = %v, want %v", i, args[i], want[i])
		}
	}
}

// A layer that is not a memory table can never match a scope row; the clause must still restrict
// (fail closed) rather than vanish.
func TestScopeFilterClause_UnknownLayerFailsClosed(t *testing.T) {
	sql, _ := ScopeFilterClause("embeddings", "e.id", []Scope{{Kind: "k", ID: "i"}})
	if !strings.Contains(sql, "0") {
		t.Fatalf("unknown layer must produce an always-false clause, got %q", sql)
	}
}

func TestFilterIDsByScopes_BatchedAndExcludesUnscoped(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	repo := NewMemoryScopeRepository(store)
	for _, id := range []string{"a1", "b1", "none"} {
		if _, err := store.writeDB.Exec(`INSERT INTO episodic_memory (id, classification, content) VALUES (?, 'x', 'c')`, id); err != nil {
			t.Fatal(err)
		}
	}
	_ = repo.TagMemoryScope(ctx, "episodic_memory", "a1", Scope{Kind: "principal", ID: "a"})
	_ = repo.TagMemoryScope(ctx, "episodic_memory", "b1", Scope{Kind: "principal", ID: "b"})

	refs := []MemoryRef{{Layer: "episodic_memory", ID: "a1"}, {Layer: "episodic_memory", ID: "b1"}, {Layer: "episodic_memory", ID: "none"}}
	got, err := repo.FilterRefsByScopes(ctx, refs, []Scope{{Kind: "principal", ID: "a"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "a1" {
		t.Fatalf("filter principal:a kept %v; want only a1 (never b1, never the unscoped row)", got)
	}
}

func TestScopesForRefs_OneBatchedLookup(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	repo := NewMemoryScopeRepository(store)
	_ = repo.TagMemoryScope(ctx, "episodic_memory", "e1", Scope{Kind: "project", ID: "p"}, Scope{Kind: "principal", ID: "a"})
	_ = repo.TagMemoryScope(ctx, "semantic_memory", "s1", Scope{Kind: "project", ID: "q"})
	got, err := repo.ScopesForRefs(ctx, []MemoryRef{{Layer: "episodic_memory", ID: "e1"}, {Layer: "semantic_memory", ID: "s1"}, {Layer: "semantic_memory", ID: "unscoped"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got[MemoryRef{Layer: "episodic_memory", ID: "e1"}]) != 2 || len(got[MemoryRef{Layer: "semantic_memory", ID: "s1"}]) != 1 {
		t.Fatalf("scopes = %v", got)
	}
	if _, ok := got[MemoryRef{Layer: "semantic_memory", ID: "unscoped"}]; ok {
		t.Fatal("unscoped row must be absent from the map")
	}
}
