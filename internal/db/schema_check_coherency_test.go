package db

import (
	"reflect"
	"testing"

	"roboticus/internal/core"
)

// TestSchemaCheck_ChannelMinimumMirrorsCoreSource is the DB-CHECK<->Go-enum
// coherency guard for the channel-minimum / complexity-level tier set. The Go
// single source (core.ValidChannelMinimums()) is enforced by the config validator
// AND mirrored by a SQL CHECK on context_snapshots.complexity_level. If the two
// drift, a config value the Go layer accepts could be rejected by the database
// write (or vice versa). This test makes that drift impossible to ship: the SQL
// CHECK list must equal the Go single source exactly, in order. The CHECK list is
// read via the exported db.CheckInList single-source extractor.
func TestSchemaCheck_ChannelMinimumMirrorsCoreSource(t *testing.T) {
	got, err := CheckInList("context_snapshots", "complexity_level")
	if err != nil {
		t.Fatalf("CheckInList(context_snapshots, complexity_level): %v", err)
	}
	want := core.ValidChannelMinimums()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SQL CHECK on complexity_level must equal core.ValidChannelMinimums();\n  sql=%v\n  go =%v", got, want)
	}
}

// NOTE: the DB-CHECK mirror for model_policies.state lives in internal/configstate
// (TestSchemaCheck_ModelStateMirrorsLLMSource), NOT here. The Go single source for
// model states is llm.ValidModelStates(), and package llm imports package db, so a
// db (or db_test) file cannot import llm without an import cycle. configstate
// imports both db and llm (neither imports configstate), so it is the package that
// can compare the two. It reads this package's DDL CHECK via the exported
// db.CheckInList accessor.
