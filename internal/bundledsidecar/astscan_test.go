package bundledsidecar

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// ─── source-tree machinery ──────────────────────────────────────────────────────────────────────
//
// Every check below resolves against the REAL tree. Checking a registry against another
// hand-written list would inherit the exact staleness this package exists to prevent.

// scannedRoots are the source roots the gate reads. Everything roboticus runs lives under one of
// them, so a copy hiding outside both would have to be outside the module.
var scannedRoots = []string{"internal", "cmd"}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

// parsedFile is one source file with the package directory it lives in, module-relative.
type parsedFile struct {
	pkg  string // "internal/llm"
	path string // "internal/llm/chat_sidecar.go"
	fset *token.FileSet
	file *ast.File
}

// parseTree parses every .go file under the scanned roots. testFiles selects _test.go files
// instead of production ones, because the two questions this gate asks are different: a structural
// fact must hold in production code, and a named test must exist in test code.
func parseTree(t *testing.T, testFiles bool) []parsedFile {
	t.Helper()
	root := repoRoot(t)
	var out []parsedFile
	for _, sub := range scannedRoots {
		err := filepath.Walk(filepath.Join(root, sub), func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			if strings.HasSuffix(path, "_test.go") != testFiles {
				return nil
			}
			fset := token.NewFileSet()
			f, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				t.Fatalf("parse %s: %v", path, perr)
			}
			rel := strings.TrimPrefix(path, root+string(filepath.Separator))
			out = append(out, parsedFile{
				pkg:  filepath.ToSlash(filepath.Dir(rel)),
				path: filepath.ToSlash(rel),
				fset: fset,
				file: f,
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", sub, err)
		}
	}
	if len(out) == 0 {
		t.Fatal("parsed no files; every check below would pass vacuously")
	}
	return out
}

// filesIn narrows a parsed tree to one package directory.
func filesIn(files []parsedFile, pkg string) []parsedFile {
	var out []parsedFile
	for _, f := range files {
		if f.pkg == pkg {
			out = append(out, f)
		}
	}
	return out
}

// qualifiedName renders a func declaration as the registry writes it: "Receiver.Method" or "Func".
func qualifiedName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	typ := fn.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	if id, ok := typ.(*ast.Ident); ok {
		return id.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}

// findFunc locates a func or method declaration by its registry-qualified name.
func findFunc(files []parsedFile, sym Symbol) (parsedFile, *ast.FuncDecl, bool) {
	for _, f := range filesIn(files, sym.Pkg) {
		for _, decl := range f.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if ok && fn.Body != nil && qualifiedName(fn) == sym.Name {
				return f, fn, true
			}
		}
	}
	return parsedFile{}, nil, false
}

// calleeNames collects the final identifier of every call inside n. The final identifier is what
// matters: `llm.ProvisionGGUF(...)` and `d.runChatSidecar(...)` both reduce to a name the registry
// can write without knowing the receiver variable an implementation happens to use. Calls inside
// nested function literals count, because a supervisor callback is still this function's code.
func calleeNames(n ast.Node) map[string]bool {
	out := map[string]bool{}
	ast.Inspect(n, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fn := call.Fun.(type) {
		case *ast.Ident:
			out[fn.Name] = true
		case *ast.SelectorExpr:
			out[fn.Sel.Name] = true
			if x, isIdent := fn.X.(*ast.Ident); isIdent {
				out[x.Name+"."+fn.Sel.Name] = true
			}
		}
		return true
	})
	return out
}

// identNames collects every identifier USED (not declared) in n, in both bare and qualified form.
// Reference is a weaker relation than call on purpose: a method registered as a value in a
// validator chain (`c.validateModelsCoherence`) is wired without ever appearing as a call.
func identNames(n ast.Node) map[string]bool {
	out := map[string]bool{}
	ast.Inspect(n, func(node ast.Node) bool {
		switch v := node.(type) {
		case *ast.SelectorExpr:
			out[v.Sel.Name] = true
			if x, ok := v.X.(*ast.Ident); ok {
				out[x.Name+"."+v.Sel.Name] = true
			}
		case *ast.Ident:
			out[v.Name] = true
		}
		return true
	})
	return out
}

// declaresSymbol reports whether pkg declares sym at top level as a func, method, type, const or var.
func declaresSymbol(files []parsedFile, sym Symbol) bool {
	if _, _, ok := findFunc(files, sym); ok {
		return true
	}
	for _, f := range filesIn(files, sym.Pkg) {
		for _, decl := range f.file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gen.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name.Name == sym.Name {
						return true
					}
				case *ast.ValueSpec:
					for _, name := range s.Names {
						if name.Name == sym.Name {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// callersOf lists "pkg.Func" for every function in the tree that calls name, skipping the
// declaration itself so a recursive reference cannot satisfy a wiring check.
func callersOf(files []parsedFile, sym Symbol) []string {
	var out []string
	for _, f := range files {
		for _, decl := range f.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if f.pkg == sym.Pkg && qualifiedName(fn) == sym.Name {
				continue
			}
			bare := sym.Name
			if i := strings.LastIndex(bare, "."); i >= 0 {
				bare = bare[i+1:]
			}
			if calleeNames(fn.Body)[bare] {
				out = append(out, f.pkg+"."+qualifiedName(fn))
			}
		}
	}
	sort.Strings(out)
	return out
}
