// Code organization: part of package db, split from schema_ddl.go (~500-line cap).
//
// CheckInList exposes the single-source extractor for `CHECK(<col> IN (...))`
// value lists in the embedded baseline DDL. It exists so coherency tests in
// OTHER packages (e.g. internal/configstate, which validates that a Go enum
// single source matches its mirroring SQL CHECK) can read the DB contract
// WITHOUT importing test-only helpers and WITHOUT re-typing the column->values
// mapping. package llm imports package db, so the model-state mirror test cannot
// live in a db_test file (it would need to import llm); routing it through this
// exported accessor lets the test live in configstate, which may import both db
// and llm.
package db

import (
	"fmt"
	"regexp"
)

// CheckInList returns the values declared in a `CHECK(<column> IN ('a','b',...))`
// constraint of the named table in the embedded baseline schema DDL, in
// declaration order. The table must be named because column names (e.g. "state")
// are not unique across tables; scoping to the table's CREATE TABLE block makes
// the extraction unambiguous. It is deliberately strict: a table or constraint
// that cannot be located returns an error rather than an empty slice, so a
// drifted, renamed, or table-misattributed constraint fails loud at the call site
// instead of silently passing on an empty set.
func CheckInList(table, column string) ([]string, error) {
	block, err := createTableBlock(table)
	if err != nil {
		return nil, err
	}
	re := regexp.MustCompile(column + `\s+TEXT[^,]*CHECK\s*\(\s*` + column + `\s+IN\s*\(([^)]*)\)`)
	m := re.FindStringSubmatch(block)
	if m == nil {
		return nil, fmt.Errorf("db: could not locate CHECK(%s IN (...)) in table %q DDL", column, table)
	}
	valRe := regexp.MustCompile(`'([^']*)'`)
	var out []string
	for _, vm := range valRe.FindAllStringSubmatch(m[1], -1) {
		out = append(out, vm[1])
	}
	return out, nil
}

// createTableBlock returns the body of `CREATE TABLE ... <table> ( ... )` for the
// named table from the embedded DDL, so column-level extraction is scoped to a
// single table.
func createTableBlock(table string) (string, error) {
	re := regexp.MustCompile(`(?s)CREATE TABLE (?:IF NOT EXISTS )?` + regexp.QuoteMeta(table) + `\s*\((.*?)\n\);`)
	m := re.FindStringSubmatch(schemaDDL)
	if m == nil {
		return "", fmt.Errorf("db: could not locate CREATE TABLE %q in schema DDL", table)
	}
	return m[1], nil
}
