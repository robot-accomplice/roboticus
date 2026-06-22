package configstate

import (
	"reflect"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// TestSchemaCheck_ModelStateMirrorsLLMSource is the DB-CHECK<->Go-enum coherency
// guard for the model lifecycle state set. The Go single source
// (llm.ValidModelStates()) is offered by the settings UI (configstate
// models.policy.state), enforced by the runtime validator (llm.IsValidModelState),
// AND mirrored by a SQL CHECK on model_policies.state (internal/db schema_ddl.go).
// If the SQL CHECK drifts from the Go set, a state the Go layer accepts could be
// rejected by the database write (or vice versa).
//
// This mirror could not live in internal/db: package llm imports package db, so a
// db_test file importing llm would create an import cycle. configstate imports BOTH
// db and llm (and neither imports configstate), so it is the only package that can
// compare the SQL CHECK against the llm single source. It reads the CHECK list via
// the exported db.CheckInList accessor.
func TestSchemaCheck_ModelStateMirrorsLLMSource(t *testing.T) {
	got, err := db.CheckInList("model_policies", "state")
	if err != nil {
		t.Fatalf("CheckInList(model_policies, state): %v", err)
	}
	want := llm.ValidModelStates()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SQL CHECK on model_policies.state must equal llm.ValidModelStates();\n  sql=%v\n  go =%v", got, want)
	}
}
