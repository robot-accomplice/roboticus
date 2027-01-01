package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

type closedInterfaceSpec struct {
	name       string
	pkgDir     string
	pkgAlias   string
	methods    []string
	exemptions map[string]string
}

var closedInterfaces = []closedInterfaceSpec{
	{
		name:     "schedule.HeartbeatTask",
		pkgDir:   "internal/schedule",
		pkgAlias: "schedule",
		methods:  []string{"Kind", "Run"},
	},
	{
		name:     "guards.Guard",
		pkgDir:   "internal/pipeline/guards",
		pkgAlias: "guards",
		methods:  []string{"Name", "Check"},
	},
	{
		name:     "guards.ContextualGuard",
		pkgDir:   "internal/pipeline/guards",
		pkgAlias: "guards",
		methods:  []string{"Name", "CheckWithContext"},
	},
	{
		name:     "mechanic.DomainRepairer",
		pkgDir:   "internal/mechanic",
		pkgAlias: "mechanic",
		methods:  []string{"Name", "Tier", "Repair"},
	},
	{
		name:     "llm.ResponseTransform",
		pkgDir:   "internal/llm",
		pkgAlias: "llm",
		methods:  []string{"Transform"},
	},
	{
		name:     "pipeline.ShortcutHandler",
		pkgDir:   "internal/pipeline",
		pkgAlias: "pipeline",
		methods:  []string{"TryMatch", "Respond"},
	},
}

// TestSlopAudit_ClosedInterfaceImplementationsAreConstructed enforces that every
// concrete implementation of a closed-implementation interface under internal/
// is constructed on at least one non-test production path, or carries a named
// exemption explaining why it is intentionally unwired.
//
// Keys on the concrete type (not on kind/enum constants) and excludes *_test.go
// files and blank-identifier interface assertions (var _ I = &T{}).
func TestSlopAudit_ClosedInterfaceImplementationsAreConstructed(t *testing.T) {
	t.Parallel()

	prodFiles := collectProductionGoFiles(t, ".")
	fset := token.NewFileSet()
	parsed := make(map[string]*ast.File, len(prodFiles))
	for _, path := range prodFiles {
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		parsed[path] = f
	}

	var failures []string
	for _, spec := range closedInterfaces {
		impls := findConcreteImplementations(parsed, spec.pkgDir, spec.methods)
		if len(impls) == 0 {
			t.Fatalf("closed interface %s in %s matched zero concrete types; update spec if methods changed", spec.name, spec.pkgDir)
		}

		implSet := make(map[string]bool, len(impls))
		for _, typ := range impls {
			implSet[typ] = true
		}
		for exempt := range spec.exemptions {
			if !implSet[exempt] {
				failures = append(failures, spec.name+": stale exemption "+exempt+" (type no longer implements interface)")
			}
		}

		for _, typ := range impls {
			if _, exempt := spec.exemptions[typ]; exempt {
				continue
			}
			if !isConstructedInProduction(parsed, spec.pkgDir, spec.pkgAlias, typ) {
				failures = append(failures, spec.name+": "+typ+" (declared in "+spec.pkgDir+") has no non-test production construction site")
			}
		}
	}

	if len(failures) > 0 {
		sort.Strings(failures)
		t.Fatalf("unwired closed-interface implementation(s):\n  %s\n\nWire each type into a production path, remove it, or add a documented exemption in slop_registration_test.go.",
			strings.Join(failures, "\n  "))
	}
}

func collectProductionGoFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if (strings.HasPrefix(name, ".") && name != ".") || name == "vendor" || name == "node_modules" || name == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		files = append(files, filepath.ToSlash(path))
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
	sort.Strings(files)
	return files
}

func findConcreteImplementations(parsed map[string]*ast.File, pkgDir string, requiredMethods []string) []string {
	methodsByType := map[string]map[string]bool{}
	interfaceTypes := map[string]bool{}
	prefix := filepath.ToSlash(pkgDir) + "/"

	for path, f := range parsed {
		dir := filepath.ToSlash(filepath.Dir(path))
		if dir != filepath.ToSlash(pkgDir) && !strings.HasPrefix(path, prefix) {
			continue
		}
		// Only inspect direct package files, not subpackages.
		if dir != filepath.ToSlash(pkgDir) {
			continue
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				if d.Tok != token.TYPE {
					continue
				}
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					if _, isIface := ts.Type.(*ast.InterfaceType); isIface {
						interfaceTypes[ts.Name.Name] = true
					}
				}
			case *ast.FuncDecl:
				if d.Recv == nil || len(d.Recv.List) == 0 {
					continue
				}
				recv := d.Recv.List[0].Type
				if star, ok := recv.(*ast.StarExpr); ok {
					recv = star.X
				}
				id, ok := recv.(*ast.Ident)
				if !ok {
					continue
				}
				if methodsByType[id.Name] == nil {
					methodsByType[id.Name] = map[string]bool{}
				}
				methodsByType[id.Name][d.Name.Name] = true
			}
		}
	}

	var out []string
	for typeName, mset := range methodsByType {
		if interfaceTypes[typeName] {
			continue
		}
		ok := true
		for _, m := range requiredMethods {
			if !mset[m] {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, typeName)
		}
	}
	sort.Strings(out)
	return out
}

func isConstructedInProduction(parsed map[string]*ast.File, pkgDir, pkgAlias, typeName string) bool {
	targetDir := filepath.ToSlash(pkgDir)
	for path, f := range parsed {
		samePkg := filepath.ToSlash(filepath.Dir(path)) == targetDir
		found := false
		ast.Inspect(f, func(n ast.Node) bool {
			if found || n == nil {
				return false
			}
			// Ignore blank-identifier compile-time assertions: var _ Iface = &Type{}
			if vs, ok := n.(*ast.ValueSpec); ok && len(vs.Names) == 1 && vs.Names[0].Name == "_" {
				return false
			}
			switch expr := n.(type) {
			case *ast.CompositeLit:
				if matchesTypeExpr(expr.Type, samePkg, pkgAlias, typeName) {
					found = true
					return false
				}
			case *ast.CallExpr:
				if id, ok := expr.Fun.(*ast.Ident); ok && id.Name == "new" && len(expr.Args) == 1 {
					if matchesTypeExpr(expr.Args[0], samePkg, pkgAlias, typeName) {
						found = true
						return false
					}
				}
			}
			return true
		})
		if found {
			return true
		}
	}
	return false
}

func matchesTypeExpr(expr ast.Expr, samePkg bool, pkgAlias, typeName string) bool {
	switch t := expr.(type) {
	case *ast.Ident:
		return samePkg && t.Name == typeName
	case *ast.SelectorExpr:
		if x, ok := t.X.(*ast.Ident); ok {
			return x.Name == pkgAlias && t.Sel.Name == typeName
		}
	}
	return false
}

// TestSlopAudit_ClosedInterfaceGateDetectsUnwiredType verifies the gate catches
// an unwired concrete implementation even when a blank-identifier compile-time
// interface assertion is present, and accepts real production construction.
func TestSlopAudit_ClosedInterfaceGateDetectsUnwiredType(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	pkgSrc := `package demo
type Task interface { Kind() string; Run() }
type WiredTask struct{}
func (*WiredTask) Kind() string { return "wired" }
func (*WiredTask) Run() {}
type UnwiredTask struct{}
func (*UnwiredTask) Kind() string { return "unwired" }
func (*UnwiredTask) Run() {}
var _ Task = &UnwiredTask{}
`
	callerSrc := `package caller
import "demo"
func wire() any { return &demo.WiredTask{} }
`
	pkgFile, err := parser.ParseFile(fset, "internal/demo/tasks.go", pkgSrc, 0)
	if err != nil {
		t.Fatalf("parse pkgSrc: %v", err)
	}
	callerFile, err := parser.ParseFile(fset, "internal/caller/wire.go", callerSrc, 0)
	if err != nil {
		t.Fatalf("parse callerSrc: %v", err)
	}

	parsed := map[string]*ast.File{
		"internal/demo/tasks.go":  pkgFile,
		"internal/caller/wire.go": callerFile,
	}

	impls := findConcreteImplementations(parsed, "internal/demo", []string{"Kind", "Run"})
	if len(impls) != 2 || impls[0] != "UnwiredTask" || impls[1] != "WiredTask" {
		t.Fatalf("impls = %v, want [UnwiredTask WiredTask]", impls)
	}
	if !isConstructedInProduction(parsed, "internal/demo", "demo", "WiredTask") {
		t.Fatal("expected WiredTask to be detected as constructed in production")
	}
	if isConstructedInProduction(parsed, "internal/demo", "demo", "UnwiredTask") {
		t.Fatal("expected UnwiredTask to be flagged as unwired despite blank-identifier assertion")
	}
}
