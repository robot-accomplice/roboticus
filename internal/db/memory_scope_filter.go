package db

import (
	"context"
	"strings"

	"roboticus/internal/core"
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
