package db

import (
	"reflect"
	"testing"
)

// TestParseColumnDefs pins the dual-format tolerance: the authoritative []ColumnDef
// object form AND the legacy seed's bare []string name form both parse, so the
// reader stops logging false "failed to deserialize" WRN and never nils a table's
// schema between seed and schema-sync.
func TestParseColumnDefs(t *testing.T) {
	objs, err := parseColumnDefs(`[{"name":"id","col_type":"INTEGER","nullable":false},{"name":"model","col_type":"TEXT","nullable":true}]`)
	if err != nil {
		t.Fatalf("object form: %v", err)
	}
	if len(objs) != 2 || objs[0].Name != "id" || objs[0].ColType != "INTEGER" || objs[1].Nullable != true {
		t.Errorf("object form mis-parsed: %+v", objs)
	}

	strs, err := parseColumnDefs(`["id","model","provider"]`)
	if err != nil {
		t.Fatalf("string form must coerce, not error: %v", err)
	}
	if want := []ColumnDef{{Name: "id"}, {Name: "model"}, {Name: "provider"}}; !reflect.DeepEqual(strs, want) {
		t.Errorf("string form: got %+v, want %+v", strs, want)
	}

	if c, err := parseColumnDefs("   "); err != nil || c != nil {
		t.Errorf("empty/blank: got (%+v,%v), want (nil,nil)", c, err)
	}
	if _, err := parseColumnDefs(`{"not":"an array"}`); err == nil {
		t.Error("genuinely malformed columns_json must still error")
	}
}
