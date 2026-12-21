package db

import (
	"context"
	"strconv"
)

// Outside text in memory: which rows an outside author wrote, and how search keeps them in their
// own pool (dreaming plan F6, docs/design/dreaming-f6-sources.md). Every reader asks this file.

// OutsideSpeakerPrefix starts the speaker of a knowledge_facts row (and the source label of its
// semantic row) that source extraction took from a tool result: outside:<tool>.
const OutsideSpeakerPrefix = "outside:"

// KnowledgeFactOutsideSQL is the SQL expression that names the outside source of the
// knowledge_facts row aliased a: the tool that read it, or ” for a fact of the principal's own
// message. Every reader that shows a typed fact to the model selects it, so the KOP-311 turn
// taint follows a fact from a mail into the band, the graph and the recall tools.
//
// It fails closed: a row whose source is not a principal message is outside, named by its source
// table. Only a row that records session_messages as its source and no outside speaker is the
// principal's.
func KnowledgeFactOutsideSQL(a string) string {
	return "(CASE WHEN COALESCE(" + a + ".speaker, '') LIKE '" + OutsideSpeakerPrefix + "%'" +
		" THEN substr(" + a + ".speaker, " + strconv.Itoa(len(OutsideSpeakerPrefix)+1) + ")" +
		" WHEN COALESCE(" + a + ".source_table, '') = '" + SourceTableSessionMessages + "' THEN ''" +
		" ELSE COALESCE(NULLIF(" + a + ".source_table, ''), 'unknown') END)"
}

// PoolSource picks the rows of a search pool by who wrote them.
type PoolSource int

const (
	// PoolAnySource keeps every row.
	PoolAnySource PoolSource = iota
	// PoolOwn keeps the rows that are not outside text: what the principal said or the agent saw.
	PoolOwn
	// PoolOutside keeps the rows that source extraction took from text an outside author wrote.
	PoolOutside
)

// SearchPool is the set of rows one search leg ranks before its limit: one memory table (Layer ""
// is every table) and, for a table that holds outside text, one source class.
//
// WHY (2026-12-16): one pool cut to N rows lets the largest class of rows take all N. A search over
// every table let 387 facts from mail push the principal's episodes out of the top 20; a search of
// semantic_memory let the same facts push out every fact the principal stated. Each class now gets
// its own N, and fusion ranks the union.
type SearchPool struct {
	Layer  string
	Source PoolSource
}

// outsideRowSQL is the one list of memory tables that can hold outside text, each with the
// predicate over its own columns that is true for an outside row. Search pools (PoolsOf), the
// recall tools (ProvenanceSQL, HasProvenance) and RowIsOutside all read it: a table added here is
// split, marked and tainted everywhere.
var outsideRowSQL = map[string]string{
	tableSemanticMemory: "COALESCE(provenance, '') = 'outside'",
	tableKnowledgeFacts: KnowledgeFactOutsideSQL(tableKnowledgeFacts) + " <> ''",
}

// provenanceColumnTables are the memory tables with a provenance column (migration 125).
var provenanceColumnTables = map[string]bool{tableSemanticMemory: true, tableProceduralMemory: true}

// PoolsOf returns the search pools of a memory table: one pool of the principal's rows and one of
// outside rows for a table in outsideRowSQL, else one pool of every row.
func PoolsOf(layer string) []SearchPool {
	if _, ok := outsideRowSQL[layer]; !ok {
		return []SearchPool{{Layer: layer}}
	}
	return []SearchPool{{Layer: layer, Source: PoolOwn}, {Layer: layer, Source: PoolOutside}}
}

// HasProvenance reports whether rows of table carry a provenance: a column, or the outside test.
func HasProvenance(table string) bool {
	_, outside := outsideRowSQL[table]
	return provenanceColumnTables[table] || outside
}

// ProvenanceSQL is the provenance of a row of table as SQL over its own columns: 'outside' for a
// row of outside text, else the provenance column, else ”.
func ProvenanceSQL(table string) string {
	base := "''"
	if provenanceColumnTables[table] {
		base = "COALESCE(provenance, '')"
	}
	if p, ok := outsideRowSQL[table]; ok {
		return "(CASE WHEN " + p + " THEN 'outside' ELSE " + base + " END)"
	}
	return base
}

// RowIsOutside reports whether one row of table holds outside text. The table name must come from
// a closed list; an unknown table has no outside rows.
func (r *FactRepository) RowIsOutside(ctx context.Context, table, id string) (bool, error) {
	p, ok := outsideRowSQL[table]
	if !ok {
		return false, nil
	}
	var n int
	err := r.store.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE id = ? AND `+p, id).Scan(&n)
	return n > 0, err
}

// PoolFilterClause is the SQL that keeps only the rows of pool, for a query whose source table
// and source id are layerCol and idCol: " AND ..." and its arguments, or nothing for every row.
// The filter is inside the SQL, before the limit. For a query that reads pool.Layer itself, pass
// layerCol "" and idCol "": the clause then tests the table's own columns.
func PoolFilterClause(layerCol, idCol string, pool SearchPool) (string, []any) {
	if pool.Layer == "" {
		return "", nil
	}
	var sql string
	var args []any
	if layerCol != "" {
		sql, args = " AND "+layerCol+" = ?", []any{pool.Layer}
	}
	pred, ok := outsideRowSQL[pool.Layer]
	if !ok || pool.Source == PoolAnySource {
		return sql, args
	}
	not := ""
	if pool.Source == PoolOwn {
		not = "NOT "
	}
	if idCol == "" {
		return sql + " AND " + not + "(" + pred + ")", args
	}
	return sql + " AND " + idCol + " " + not + "IN (SELECT id FROM " + pool.Layer + " WHERE " + pred + ")", args
}
