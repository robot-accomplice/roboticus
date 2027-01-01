package db

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"roboticus/internal/core"
)

// Scope tags one memory row with a (kind, id) pair such as principal:a or project:p1. The engine
// attaches no meaning to a kind; callers define them. It lives in package db so the retrieval
// package (which already imports db) can embed it without an import cycle.
type Scope struct {
	Kind string
	ID   string
}

// MemoryScopeLayers is the one list of memory tables that can carry scope tags. The CHECK in
// migration 101, the SQL helpers and the tests all derive from it; a test asserts the migration's
// CHECK accepts exactly these.
var MemoryScopeLayers = []string{
	"working_memory", tableEpisodicMemory, tableSemanticMemory,
	tableProceduralMemory, "relationship_memory", tableKnowledgeFacts,
}

// IsMemoryScopeLayer reports whether layer is a table that can carry scope tags.
func IsMemoryScopeLayer(layer string) bool {
	for _, l := range MemoryScopeLayers {
		if l == layer {
			return true
		}
	}
	return false
}

// MemoryScopeRepository reads and writes memory_scope.
type MemoryScopeRepository struct {
	store *Store
}

// NewMemoryScopeRepository builds the repository over store.
func NewMemoryScopeRepository(store *Store) *MemoryScopeRepository {
	return &MemoryScopeRepository{store: store}
}

func validateScopeTarget(layer, rowID string, scopes []Scope) error {
	if !IsMemoryScopeLayer(layer) {
		return fmt.Errorf("memory scope: %q is not a memory layer", layer)
	}
	if rowID == "" {
		return fmt.Errorf("memory scope: empty row id for layer %s", layer)
	}
	for _, s := range scopes {
		if s.Kind == "" || s.ID == "" {
			return fmt.Errorf("memory scope: scope kind and id must both be non-empty (got %q:%q)", s.Kind, s.ID)
		}
	}
	return nil
}

// TagMemoryScope attaches scopes to a row. Already-present scopes are ignored. All scopes are
// written in one transaction, so a rejected batch writes nothing.
func (r *MemoryScopeRepository) TagMemoryScope(ctx context.Context, layer, rowID string, scopes ...Scope) error {
	if err := validateScopeTarget(layer, rowID, scopes); err != nil {
		return err
	}
	return r.store.InTx(ctx, func(tx *sql.Tx) error {
		for _, s := range scopes {
			if _, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO memory_scope (memory_layer, memory_row_id, scope_kind, scope_id) VALUES (?, ?, ?, ?)`,
				layer, rowID, s.Kind, s.ID); err != nil {
				return core.WrapError(core.ErrDatabase, "tag memory scope", err)
			}
		}
		return nil
	})
}

// UntagMemoryScope removes the named scopes from a row. Scopes the row does not carry are ignored.
func (r *MemoryScopeRepository) UntagMemoryScope(ctx context.Context, layer, rowID string, scopes ...Scope) error {
	if err := validateScopeTarget(layer, rowID, scopes); err != nil {
		return err
	}
	return r.store.InTx(ctx, func(tx *sql.Tx) error {
		for _, s := range scopes {
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM memory_scope WHERE memory_layer = ? AND memory_row_id = ? AND scope_kind = ? AND scope_id = ?`,
				layer, rowID, s.Kind, s.ID); err != nil {
				return core.WrapError(core.ErrDatabase, "untag memory scope", err)
			}
		}
		return nil
	})
}

// ListMemoryScopes returns the scopes on a row, ordered by kind then id.
func (r *MemoryScopeRepository) ListMemoryScopes(ctx context.Context, layer, rowID string) ([]Scope, error) {
	if err := validateScopeTarget(layer, rowID, nil); err != nil {
		return nil, err
	}
	rows, err := r.store.QueryContext(ctx,
		`SELECT scope_kind, scope_id FROM memory_scope WHERE memory_layer = ? AND memory_row_id = ? ORDER BY scope_kind, scope_id`,
		layer, rowID)
	if err != nil {
		return nil, core.WrapError(core.ErrDatabase, "list memory scopes", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Scope
	for rows.Next() {
		var s Scope
		if err := rows.Scan(&s.Kind, &s.ID); err != nil {
			return nil, core.WrapError(core.ErrDatabase, "scan memory scope", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SortScopes orders scopes by kind then id, in place, and returns them.
func SortScopes(scopes []Scope) []Scope {
	sort.Slice(scopes, func(i, j int) bool {
		if scopes[i].Kind != scopes[j].Kind {
			return scopes[i].Kind < scopes[j].Kind
		}
		return scopes[i].ID < scopes[j].ID
	})
	return scopes
}

// ScopeKey renders a scope set as a stable string for equality comparison (dedup guard).
func ScopeKey(scopes []Scope) string {
	cp := append([]Scope(nil), scopes...)
	SortScopes(cp)
	parts := make([]string, len(cp))
	for i, s := range cp {
		parts[i] = s.Kind + "\x1f" + s.ID
	}
	return strings.Join(parts, "\x1e")
}
