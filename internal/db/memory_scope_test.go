package db

import (
	"context"
	"reflect"
	"testing"
)

// memoryLayerSeed holds the minimal INSERT for one row with id "row-1" in each memory table. Keyed
// by the layer name so a layer added to MemoryScopeLayers without a seed fails loudly below.
var memoryLayerSeed = map[string]string{
	"working_memory":      `INSERT INTO working_memory (id, session_id, entry_type, content) VALUES ('row-1','s','note','c')`,
	"episodic_memory":     `INSERT INTO episodic_memory (id, classification, content) VALUES ('row-1','x','c')`,
	"semantic_memory":     `INSERT INTO semantic_memory (id, category, key, value) VALUES ('row-1','cat','k','v')`,
	"procedural_memory":   `INSERT INTO procedural_memory (id, name, steps) VALUES ('row-1','n','s')`,
	"relationship_memory": `INSERT INTO relationship_memory (id, entity_id) VALUES ('row-1','e')`,
	"knowledge_facts":     `INSERT INTO knowledge_facts (id, subject, relation, object) VALUES ('row-1','a','uses','b')`,
}

func seedMemoryRow(t *testing.T, store *Store, layer string) {
	t.Helper()
	q, ok := memoryLayerSeed[layer]
	if !ok {
		t.Fatalf("no seed INSERT for memory layer %q: add one to memoryLayerSeed", layer)
	}
	if _, err := store.writeDB.Exec(q); err != nil {
		t.Fatalf("seed %s: %v", layer, err)
	}
}

// The CHECK list in the migration and the Go list must name the same six tables, or a layer could
// be taggable in Go and rejected by SQL (or the reverse).
func TestMemoryScopeLayersMatchSQLCheck(t *testing.T) {
	store := testStore(t)
	for _, layer := range MemoryScopeLayers {
		if _, err := store.writeDB.Exec(
			`INSERT INTO memory_scope (memory_layer, memory_row_id, scope_kind, scope_id) VALUES (?, 'r', 'k', 'i')`, layer); err != nil {
			t.Errorf("layer %q is in MemoryScopeLayers but the table rejects it: %v", layer, err)
		}
	}
	if _, err := store.writeDB.Exec(
		`INSERT INTO memory_scope (memory_layer, memory_row_id, scope_kind, scope_id) VALUES ('embeddings', 'r', 'k', 'i')`); err == nil {
		t.Error("a non-memory layer must be rejected by the CHECK constraint")
	}
	for _, empty := range [][2]string{{"", "i"}, {"k", ""}} {
		if _, err := store.writeDB.Exec(
			`INSERT INTO memory_scope (memory_layer, memory_row_id, scope_kind, scope_id) VALUES ('episodic_memory', 'r2', ?, ?)`, empty[0], empty[1]); err == nil {
			t.Errorf("empty scope kind/id %v must be rejected", empty)
		}
	}
}

// A scope row must die with its memory row. Without the trigger a deleted row's scope tags would
// linger and, since ids are reusable, could re-attach to an unrelated row (privacy leak).
func TestMemoryScopeDeleteTriggersCoverEveryLayer(t *testing.T) {
	for _, layer := range MemoryScopeLayers {
		t.Run(layer, func(t *testing.T) {
			store := testStore(t)
			seedMemoryRow(t, store, layer)
			if err := NewMemoryScopeRepository(store).TagMemoryScope(context.Background(), layer, "row-1",
				Scope{"principal", "a"}, Scope{"project", "p"}); err != nil {
				t.Fatalf("tag: %v", err)
			}
			if _, err := store.writeDB.Exec(`DELETE FROM ` + layer + ` WHERE id = 'row-1'`); err != nil {
				t.Fatalf("delete row: %v", err)
			}
			var n int
			if err := store.writeDB.QueryRow(`SELECT COUNT(*) FROM memory_scope WHERE memory_layer = ? AND memory_row_id = 'row-1'`, layer).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Fatalf("%d memory_scope rows survived the delete of their %s row", n, layer)
			}
		})
	}
}

// Deleting a row in one layer must not touch another layer's scopes for the same id.
func TestMemoryScopeDeleteTriggerIsLayerScoped(t *testing.T) {
	store := testStore(t)
	seedMemoryRow(t, store, "episodic_memory")
	seedMemoryRow(t, store, "semantic_memory")
	repo := NewMemoryScopeRepository(store)
	ctx := context.Background()
	for _, layer := range []string{"episodic_memory", "semantic_memory"} {
		if err := repo.TagMemoryScope(ctx, layer, "row-1", Scope{"principal", "a"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.writeDB.Exec(`DELETE FROM episodic_memory WHERE id = 'row-1'`); err != nil {
		t.Fatal(err)
	}
	got, err := repo.ListMemoryScopes(ctx, "semantic_memory", "row-1")
	if err != nil || len(got) != 1 {
		t.Fatalf("semantic scopes after episodic delete = %v, %v; want 1 kept", got, err)
	}
}

func TestTagMemoryScope_IdempotentAndStableOrder(t *testing.T) {
	store := testStore(t)
	repo := NewMemoryScopeRepository(store)
	ctx := context.Background()
	seedMemoryRow(t, store, "episodic_memory")
	in := []Scope{{"project", "p1"}, {"principal", "a"}, {"project", "p1"}}
	if err := repo.TagMemoryScope(ctx, "episodic_memory", "row-1", in...); err != nil {
		t.Fatalf("tag: %v", err)
	}
	if err := repo.TagMemoryScope(ctx, "episodic_memory", "row-1", Scope{"principal", "a"}); err != nil {
		t.Fatalf("re-tag must be a no-op, got %v", err)
	}
	got, err := repo.ListMemoryScopes(ctx, "episodic_memory", "row-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []Scope{{"principal", "a"}, {"project", "p1"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scopes = %v, want %v (deduplicated, sorted by kind then id)", got, want)
	}
}

func TestTagMemoryScope_RejectsBadInputAtomically(t *testing.T) {
	store := testStore(t)
	repo := NewMemoryScopeRepository(store)
	ctx := context.Background()
	if err := repo.TagMemoryScope(ctx, "embeddings", "r", Scope{"k", "i"}); err == nil {
		t.Error("unknown layer must be rejected")
	}
	if err := repo.TagMemoryScope(ctx, "episodic_memory", "r", Scope{"principal", "a"}, Scope{"", "x"}); err == nil {
		t.Error("empty scope kind must be rejected")
	}
	// One tx: the valid first scope must not have been written when the second was rejected.
	got, _ := repo.ListMemoryScopes(ctx, "episodic_memory", "r")
	if len(got) != 0 {
		t.Fatalf("partial write survived a rejected batch: %v", got)
	}
	if err := repo.TagMemoryScope(ctx, "episodic_memory", "", Scope{"k", "i"}); err == nil {
		t.Error("empty row id must be rejected")
	}
}

func TestUntagMemoryScope_RemovesOnlyNamedScopes(t *testing.T) {
	store := testStore(t)
	repo := NewMemoryScopeRepository(store)
	ctx := context.Background()
	seedMemoryRow(t, store, "episodic_memory")
	_ = repo.TagMemoryScope(ctx, "episodic_memory", "row-1", Scope{"principal", "a"}, Scope{"project", "p"})
	if err := repo.UntagMemoryScope(ctx, "episodic_memory", "row-1", Scope{"project", "p"}); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.ListMemoryScopes(ctx, "episodic_memory", "row-1")
	if !reflect.DeepEqual(got, []Scope{{"principal", "a"}}) {
		t.Fatalf("after untag = %v, want only principal:a", got)
	}
}
