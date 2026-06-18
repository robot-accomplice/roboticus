package db

import (
	"reflect"
	"regexp"
	"testing"

	"roboticus/internal/core"
)

// extractCheckInList pulls the value list out of a `CHECK(<col> IN ('a','b',...))`
// constraint in the embedded schema DDL, returning the values in declaration
// order. It is deliberately strict: a column whose CHECK cannot be located fails
// the test loudly rather than silently passing on an empty set.
func extractCheckInList(t *testing.T, ddl, column string) []string {
	t.Helper()
	re := regexp.MustCompile(column + `\s+TEXT[^,]*CHECK\s*\(\s*` + column + `\s+IN\s*\(([^)]*)\)`)
	m := re.FindStringSubmatch(ddl)
	if m == nil {
		t.Fatalf("could not locate CHECK(%s IN (...)) in schema DDL", column)
	}
	valRe := regexp.MustCompile(`'([^']*)'`)
	var out []string
	for _, vm := range valRe.FindAllStringSubmatch(m[1], -1) {
		out = append(out, vm[1])
	}
	return out
}

// TestSchemaCheck_ChannelMinimumMirrorsCoreSource is the DB-CHECK<->Go-enum
// coherency guard for the channel-minimum / complexity-level tier set. The Go
// single source (core.ValidChannelMinimums()) is enforced by the config validator
// AND mirrored by a SQL CHECK on context_snapshots.complexity_level. If the two
// drift, a config value the Go layer accepts could be rejected by the database
// write (or vice versa). This test makes that drift impossible to ship: the SQL
// CHECK list must equal the Go single source exactly, in order.
func TestSchemaCheck_ChannelMinimumMirrorsCoreSource(t *testing.T) {
	got := extractCheckInList(t, schemaDDL, "complexity_level")
	want := core.ValidChannelMinimums()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SQL CHECK on complexity_level must equal core.ValidChannelMinimums();\n  sql=%v\n  go =%v", got, want)
	}
}

// NOTE (follow-up, intentionally not implemented here): the same DB-CHECK mirror
// for model_policies.state cannot live in this package. The Go single source for
// model states is llm.ValidModelStates(), and package llm imports package db, so a
// db (or db_test) file cannot import llm without an import cycle. Implementing the
// state mirror requires either relocating the model-state set into core (which
// owns no model-routing logic) or exporting the DDL for a configstate-side test
// (which imports both core and llm). Deferred for that structural reason, not by
// oversight — tracked alongside the serializer<->endpoint provider-matrix test.
