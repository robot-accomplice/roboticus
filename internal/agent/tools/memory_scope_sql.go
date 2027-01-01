package tools

import (
	"context"

	"roboticus/internal/agent/memory"
	"roboticus/internal/db"
)

// The scope filter is a hard boundary (see memory/scope_context.go), and recall_memory plus the
// injected memory index are model-facing retrieval paths, so each of their queries carries it.
// With no filter on ctx both helpers return "" and nil, and the queries are unchanged.

// scopeSQLForTable is the filter fragment for a query on one memory table whose row id column is
// idExpr. A table that cannot carry scope tags yields a clause that matches nothing (fail closed).
func scopeSQLForTable(ctx context.Context, table, idExpr string) (string, []any) {
	return db.ScopeFilterClause(table, idExpr, memory.ScopeFiltersFrom(ctx))
}

// scopeSQLForIndexed is the filter fragment for a query over memory_fts or memory_index, where the
// layer is a column. layerCol and idExpr are fixed identifiers written in code.
func scopeSQLForIndexed(ctx context.Context, layerCol, idExpr string) (string, []any) {
	return db.ScopeFilterClauseCol(layerCol, idExpr, memory.ScopeFiltersFrom(ctx))
}
