package archfitness

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Field ceilings for the two structs KOP-441 shrinks. A count may only go
// down: lower the ceiling in the same change that removes a field.
const (
	pipelineFieldCeiling        = 23 // KOP-441 slice 14: inflight.Trackers (-2), turnsettings.Settings (-3). Slice 13: slowpath.Informer (-2), modelHistory removed (-1), sessionlock.Locks (-1), grounding.Seams (-2), pathroots.Roots (-3)
	pipelineContextFieldCeiling = 31 // measured at KOP-441 slice 1
)

// pipelineSubpackageImports returns every edge where a sub-package of
// internal/pipeline imports internal/pipeline itself. The match is exact, not
// `under`: a sub-package may import a sibling (a future turntypes, say), but
// an import of the parent makes the split a cycle in waiting.
func pipelineSubpackageImports(g importGraph) []string {
	var bad []string
	for pkg, imps := range g.direct {
		if !strings.HasPrefix(pkg, pipelinePkg+"/") {
			continue
		}
		for _, imp := range imps {
			if imp == pipelinePkg {
				bad = append(bad, rel(pkg)+" -> "+rel(imp))
			}
		}
	}
	sort.Strings(bad)
	return bad
}

func TestPipelineSubpackagesDoNotImportPipeline(t *testing.T) {
	if bad := pipelineSubpackageImports(loadGraph(t)); len(bad) > 0 {
		t.Fatalf("sub-packages of internal/pipeline import the parent (KOP-441): %v\n"+
			"Move the shared type into the sub-package, or into a leaf package both import.", bad)
	}
}

// TestPipelineSubpackagesDoNotImportPipeline_Detects proves the check finds a
// parent import, and that a sibling import and a same-prefix package pass.
func TestPipelineSubpackagesDoNotImportPipeline_Detects(t *testing.T) {
	g := importGraph{direct: map[string][]string{
		pipelinePkg + "/classify":  {pipelinePkg},
		pipelinePkg + "/turntypes": nil,
		pipelinePkg + "/guards":    {pipelinePkg + "/turntypes"},
		pipelinePkg + "extra":      {pipelinePkg},
		pipelinePkg:                {pipelinePkg + "/classify"},
	}}
	got := pipelineSubpackageImports(g)
	if len(got) != 1 || got[0] != "internal/pipeline/classify -> internal/pipeline" {
		t.Fatalf("got %v, want only the classify -> pipeline edge", got)
	}
}

// structFieldCount parses one file and counts the fields of the named struct.
// Each name in `a, b T` counts once; an embedded field counts once.
func structFieldCount(path, typeName string) (int, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		return 0, err
	}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts := spec.(*ast.TypeSpec)
			st, ok := ts.Type.(*ast.StructType)
			if !ok || ts.Name.Name != typeName {
				continue
			}
			n := 0
			for _, field := range st.Fields.List {
				n += max(len(field.Names), 1)
			}
			return n, nil
		}
	}
	return 0, fmt.Errorf("struct %s not found in %s", typeName, path)
}

// checkFieldCeiling fails when got is above the ceiling (the struct grew) or
// below it (the ceiling is stale and must come down with the change).
func checkFieldCeiling(name string, got, ceiling int) error {
	switch {
	case got > ceiling:
		return fmt.Errorf("%s has %d fields, ceiling %d: group the new state in a sub-package type (KOP-441)", name, got, ceiling)
	case got < ceiling:
		return fmt.Errorf("%s has %d fields, ceiling %d: lower the ceiling to %d", name, got, ceiling, got)
	}
	return nil
}

func TestPipelineFieldCounts(t *testing.T) {
	dir := filepath.Join(repoRoot(), "internal", "pipeline")
	for _, c := range []struct {
		file, typeName string
		ceiling        int
	}{
		{"pipeline.go", "Pipeline", pipelineFieldCeiling},
		{"pipeline_context.go", "pipelineContext", pipelineContextFieldCeiling},
	} {
		path := filepath.Join(dir, c.file)
		// The go test cache keys on files the test binary stats, so the
		// stat makes an edit to the struct re-run this test.
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
		got, err := structFieldCount(path, c.typeName)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkFieldCeiling(c.typeName, got, c.ceiling); err != nil {
			t.Error(err)
		}
	}
}

// TestPipelineFieldCounts_Detects proves the counter counts grouped names
// separately and that the ceiling fails in both directions.
func TestPipelineFieldCounts_Detects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.go")
	src := "package p\n\ntype S struct {\n\ta, b int\n\tc string\n\tfmt.Stringer\n}\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := structFieldCount(path, "S")
	if err != nil {
		t.Fatal(err)
	}
	if got != 4 {
		t.Fatalf("counted %d fields, want 4 (a, b, c, embedded Stringer)", got)
	}
	if checkFieldCeiling("S", got, got-1) == nil {
		t.Error("ceiling accepted a new field")
	}
	if checkFieldCeiling("S", got, got+1) == nil {
		t.Error("ceiling accepted a stale value")
	}
	if checkFieldCeiling("S", got, got) != nil {
		t.Error("ceiling rejected an exact count")
	}
}
