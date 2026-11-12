package db

import (
	"context"
	"strings"
	"sync/atomic"

	"kopos/internal/core"
)

// MemoryRef names one memory row: the table and its id.
type MemoryRef struct {
	Layer string
	ID    string
}

// scopeExistsFragment is one hard-filter predicate: the row must carry the scope. The layer is
// bound as an argument (or compared to a column), never concatenated from caller input.
const scopeExistsFragment = ` AND EXISTS (SELECT 1 FROM memory_scope s WHERE s.memory_layer = %LAYER% AND s.memory_row_id = %ID% AND s.scope_kind = ? AND s.scope_id = ?)`

// scopeFalseFragment is the fail-closed clause for a filter that cannot be applied.
const scopeFalseFragment = ` AND 0`

// ScopeFilterClause builds the hard-filter fragment for a query on one memory table. idExpr is the
// SQL expression of the row id (for example "e.id"). The result starts with " AND " so it appends
// to an existing WHERE, and its args are in placeholder order. With no filters it returns "" and
// no args, so an unscoped call leaves the query unchanged. Every filter is ANDed, and a row with
// no scope tags satisfies none of them: a filter excludes unscoped rows by design (it is the
// privacy boundary for a principal scope).
func ScopeFilterClause(layer, idExpr string, filters []Scope) (string, []any) {
	if len(filters) == 0 {
		return "", nil
	}
	if !IsMemoryScopeLayer(layer) {
		return scopeFalseFragment, nil
	}
	return scopeFilterClause("?", layer, idExpr, filters)
}

// ScopeFilterClauseCol is ScopeFilterClause for a query that spans tables, where the layer is a
// column (for example memory_fts.source_table or memory_index.source_table) rather than a constant.
// layerCol and idExpr must be fixed identifiers written in code, never user input.
func ScopeFilterClauseCol(layerCol, idExpr string, filters []Scope) (string, []any) {
	if len(filters) == 0 {
		return "", nil
	}
	return scopeFilterClause(layerCol, "", idExpr, filters)
}

func scopeFilterClause(layerExpr, layerArg, idExpr string, filters []Scope) (string, []any) {
	var b strings.Builder
	var args []any
	frag := strings.NewReplacer("%LAYER%", layerExpr, "%ID%", idExpr).Replace(scopeExistsFragment)
	for _, f := range filters {
		b.WriteString(frag)
		if layerArg != "" {
			args = append(args, layerArg)
		}
		args = append(args, f.Kind, f.ID)
	}
	return b.String(), args
}

// refBatchSize bounds one batched lookup so the statement stays under SQLite's variable limit.
const refBatchSize = 200

// ScopesForRefs returns the scope tags of every given row in batched queries (never one per row).
// Rows with no tags are absent from the map.
func (r *MemoryScopeRepository) ScopesForRefs(ctx context.Context, refs []MemoryRef) (map[MemoryRef][]Scope, error) {
	out := make(map[MemoryRef][]Scope)
	for start := 0; start < len(refs); start += refBatchSize {
		end := min(start+refBatchSize, len(refs))
		batch := refs[start:end]
		conds := make([]string, len(batch))
		args := make([]any, 0, len(batch)*2)
		for i, ref := range batch {
			conds[i] = "(memory_layer = ? AND memory_row_id = ?)"
			args = append(args, ref.Layer, ref.ID)
		}
		rows, err := r.store.QueryContext(ctx,
			`SELECT memory_layer, memory_row_id, scope_kind, scope_id FROM memory_scope WHERE `+
				strings.Join(conds, " OR ")+` ORDER BY scope_kind, scope_id`, args...)
		if err != nil {
			return nil, core.WrapError(core.ErrDatabase, "scopes for refs", err)
		}
		for rows.Next() {
			var ref MemoryRef
			var s Scope
			if err := rows.Scan(&ref.Layer, &ref.ID, &s.Kind, &s.ID); err != nil {
				_ = rows.Close()
				return nil, core.WrapError(core.ErrDatabase, "scan scopes for refs", err)
			}
			out[ref] = append(out[ref], s)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

// FilterRefsByScopes keeps only the rows that carry EVERY filter scope. It is the post-filter for
// paths that cannot push the filter into their own SQL (the in-memory vector index). A lookup
// error returns no rows: a filter that cannot be checked must not pass anything (fail closed).
func (r *MemoryScopeRepository) FilterRefsByScopes(ctx context.Context, refs []MemoryRef, filters []Scope) ([]MemoryRef, error) {
	if len(filters) == 0 {
		return refs, nil
	}
	have, err := r.ScopesForRefs(ctx, refs)
	if err != nil {
		return nil, err
	}
	var kept []MemoryRef
	for _, ref := range refs {
		if carriesAll(have[ref], filters) {
			kept = append(kept, ref)
		}
	}
	return kept, nil
}

func carriesAll(have, want []Scope) bool {
	set := make(map[Scope]struct{}, len(have))
	for _, s := range have {
		set[s] = struct{}{}
	}
	for _, w := range want {
		if _, ok := set[w]; !ok {
			return false
		}
	}
	return true
}

// scopedVectorResults is the hybrid search's vector leg: ScopedVectorSearch for twice the limit.
func scopedVectorResults(ctx context.Context, store *Store, idx VectorIndex, emb []float32, limit int, filters []Scope) []VectorSearchResult {
	return ScopedVectorSearch(ctx, store, idx, emb, limit*2, filters)
}

// ScopedVectorSearch searches the in-memory vector index for up to k results and, when filters are
// set, keeps only results that carry every filter scope. The index cannot filter inside its own
// search, so it is asked for scopedVectorOverfetch times k and post-filtered. A scope lookup
// failure returns nothing (fail closed).
func ScopedVectorSearch(ctx context.Context, store *Store, idx VectorIndex, emb []float32, k int, filters []Scope) []VectorSearchResult {
	if len(filters) == 0 {
		return idx.Search(emb, k)
	}
	raw := idx.Search(emb, k*scopedVectorOverfetch)
	refs := make([]MemoryRef, len(raw))
	for i, r := range raw {
		refs[i] = MemoryRef{Layer: r.SourceTable, ID: r.SourceID}
	}
	kept, err := NewMemoryScopeRepository(store).FilterRefsByScopes(ctx, refs, filters)
	if err != nil {
		recordScopeDrops(ctx, len(raw))
		return nil
	}
	keep := make(map[MemoryRef]struct{}, len(kept))
	for _, k := range kept {
		keep[k] = struct{}{}
	}
	var out []VectorSearchResult
	for _, r := range raw {
		if _, ok := keep[MemoryRef{Layer: r.SourceTable, ID: r.SourceID}]; ok {
			out = append(out, r)
		}
	}
	recordScopeDrops(ctx, len(raw)-len(out))
	if len(out) > k {
		out = out[:k]
	}
	return out
}

// ScopeDropCounter counts the candidates a scope filter removed in Go code (the vector
// post-filter). SQL-side filtering removes rows before they are read, so those removals are not
// counted: counting them would need a second, unfiltered query on every call.
type ScopeDropCounter struct{ dropped atomic.Int64 }

// Dropped returns the number of candidates removed so far.
func (c *ScopeDropCounter) Dropped() int { return int(c.dropped.Load()) }

type scopeDropCounterKey struct{}

// WithScopeDropCounter returns ctx carrying a fresh counter, and the counter.
func WithScopeDropCounter(ctx context.Context) (context.Context, *ScopeDropCounter) {
	c := &ScopeDropCounter{}
	return context.WithValue(ctx, scopeDropCounterKey{}, c), c
}

func recordScopeDrops(ctx context.Context, n int) {
	if c, _ := ctx.Value(scopeDropCounterKey{}).(*ScopeDropCounter); c != nil && n > 0 {
		c.dropped.Add(int64(n))
	}
}
