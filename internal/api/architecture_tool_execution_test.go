package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// toolExecutorMethods are the methods that run a plugin or MCP tool directly. A call to one
// skips the pipeline: tool policy, the approval gate, RBAC tool scoping and the turn ledger.
var toolExecutorMethods = map[string]bool{"ExecuteTool": true, "CallTool": true}

// TestArchitecture_HTTPDoesNotExecuteToolsDirectly keeps tool execution behind the pipeline. An
// HTTP route once called plugin.Registry.ExecuteTool for any authenticated caller, with no policy
// check, no approval and no audit record. The API package must start tool work through the
// pipeline, never through an executor.
func TestArchitecture_HTTPDoesNotExecuteToolsDirectly(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Errorf("parse %s: %v", path, err)
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && toolExecutorMethods[sel.Sel.Name] {
				t.Errorf("%s calls %s directly; run tools through the pipeline", fset.Position(call.Pos()), sel.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
