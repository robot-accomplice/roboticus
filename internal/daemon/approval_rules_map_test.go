package daemon

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// An approval setting the operator writes in roboticus.toml must reach every approval manager that can
// gate a turn with an operator present. KOP-391 added spend_threshold and require_confirmation to
// the daemon copy only, so a TUI turn ignored both with no warning. These tests hold the copy in
// one place and hold that place complete.

// Every policy field must have a core field of the same name, and approvalsConfig must copy it.
// A field the helper drops stays zero, which for a gate means "off".
func TestApprovalsConfig_CopiesEveryField(t *testing.T) {
	var src core.ApprovalsConfig
	sv := reflect.ValueOf(&src).Elem()
	for i := 0; i < sv.NumField(); i++ {
		f := sv.Field(i)
		switch f.Kind() {
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Int:
			f.SetInt(7)
		case reflect.Float64:
			f.SetFloat(2.5)
		case reflect.String:
			f.SetString("x")
		case reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
			if e := f.Index(0); e.Kind() == reflect.String {
				e.SetString("x")
			} else if e.Kind() == reflect.Struct {
				e.FieldByName("Name").SetString("x")
			}
		default:
			t.Fatalf("core.ApprovalsConfig.%s has kind %s; teach this test to populate it",
				sv.Type().Field(i).Name, f.Kind())
		}
	}

	got := reflect.ValueOf(approvalsConfig(&core.Config{Approvals: src}))
	for i := 0; i < got.NumField(); i++ {
		name := got.Type().Field(i).Name
		if !sv.FieldByName(name).IsValid() {
			t.Errorf("policy.ApprovalsConfig.%s has no core.ApprovalsConfig field to copy from", name)
			continue
		}
		if got.Field(i).IsZero() {
			t.Errorf("approvalsConfig does not copy %s", name)
		}
	}
}

// A second hand-written copy is how KOP-391 dropped two fields. The one other literal allowed is
// the no-operator runtime, which keeps only BlockedTools on purpose (see benchmark_runtime.go).
func TestApprovalsConfig_OnlyBuiltByHelper(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") || path == "approval_rules_map.go" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if !strings.Contains(line, "policy.ApprovalsConfig{") {
				continue
			}
			found++
			if !strings.Contains(line, "policy.ApprovalsConfig{BlockedTools:") {
				t.Errorf("%s:%d builds policy.ApprovalsConfig by hand; use approvalsConfig(cfg)", path, i+1)
			}
		}
	}
	// The no-operator literal exists, so the scan reads the right files.
	if found == 0 {
		t.Error("found no policy.ApprovalsConfig literal; the scan is not reading the daemon sources")
	}
}
