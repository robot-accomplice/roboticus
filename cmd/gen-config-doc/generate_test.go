package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"roboticus/internal/configstate"
	"roboticus/internal/core"
)

func coreDir(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return filepath.Join(dir, "internal", "core")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

// The generated doc must cover EVERY top-level Config section and every enum-constrained field —
// structural completeness is the guarantee that no config question returns "not documented" (KOP-92 (#325)).
func TestGenerate_StructurallyComplete(t *testing.T) {
	out, err := generate(coreDir(t))
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	// Every exported top-level Config field yields a section header.
	sections := strings.Count(out, "\n## ")
	wantSections := 0
	ct := reflect.TypeOf(core.DefaultConfig())
	for i := 0; i < ct.NumField(); i++ {
		f := ct.Field(i)
		if f.IsExported() && tomlTag(f) != "" && tomlTag(f) != "-" {
			wantSections++
		}
	}
	if sections != wantSections {
		t.Errorf("generated %d sections, want %d (one per top-level Config field)", sections, wantSections)
	}

	// Every enum-constrained field appears as a row key ending in its leaf segment. Keys may be
	// dotted (nested struct: `routing.mode`; map value: `policy.<name>.state`), so match the leaf
	// as the terminal segment of a backtick-wrapped key rather than a bare `leaf`.
	for _, path := range configstate.EnumeratedFieldPaths() {
		leaf := path[strings.LastIndex(path, ".")+1:]
		if !strings.Contains(out, "`"+leaf+"`") && !strings.Contains(out, "."+leaf+"`") {
			t.Errorf("enum field %q (key %q) missing from generated doc", path, leaf)
		}
	}

	// Nested structs flatten with dotted keys (e.g. models.routing.mode -> `routing.mode`).
	if !strings.Contains(out, "`routing.mode`") {
		t.Error("nested struct field routing.mode not flattened into the models section")
	}
}

// elemStruct must unwrap NESTED container layers. A []*T or map[string]*T config field is still
// a container of config structs; stopping after one layer would render it as an opaque leaf and
// silently drop T's fields from both the doc and the completeness lint, without failing either.
// Uses REAL internal/core types: isLeafStruct treats any struct outside internal/core as opaque,
// so a locally-declared fixture would make this assertion vacuous.
func TestElemStruct_UnwrapsNestedContainers(t *testing.T) {
	entry := reflect.TypeOf(core.MCPServerEntry{})
	cases := []struct {
		name string
		typ  reflect.Type
		want reflect.Type
	}{
		{"plain struct is not a container", entry, nil},
		{"pointer", reflect.PointerTo(entry), entry},
		{"slice", reflect.SliceOf(entry), entry},
		{"slice of pointer", reflect.SliceOf(reflect.PointerTo(entry)), entry},
		{"map of pointer", reflect.MapOf(reflect.TypeOf(""), reflect.PointerTo(entry)), entry},
		{"slice of slice", reflect.SliceOf(reflect.SliceOf(entry)), entry},
		{"scalar slice", reflect.TypeOf([]string{}), nil},
		{"scalar", reflect.TypeOf(""), nil},
	}
	for _, tc := range cases {
		got := elemStruct(tc.typ)
		if got != tc.want {
			t.Errorf("%s: elemStruct(%s) = %v, want %v", tc.name, tc.typ, got, tc.want)
		}
	}
}
