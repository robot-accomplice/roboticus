package cmd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoEmDashInUserFacingStrings enforces the project style rule: no em dash
// (U+2014) in user-facing output. Em dashes must be recast to commas, colons,
// periods, or parentheses (never a hyphen substitute). This scans string LITERALS
// via the Go AST — so code comments and en dashes are exempt — under cmd/ and
// internal/. Regressions here are a formatting defect the operator flagged directly
// (the mechanic/CLI output "looked terrible"); the guard keeps it from creeping back.
func TestNoEmDashInUserFacingStrings(t *testing.T) {
	const emDash = "—"
	roots := []string{"../cmd", "../internal"}
	var offenders []string
	for _, root := range roots {
		if err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				switch d.Name() {
				case "vendor", "node_modules", "testdata":
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			fset := token.NewFileSet()
			f, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				return nil // unparseable file is not this test's concern
			}
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				if strings.Contains(lit.Value, emDash) {
					offenders = append(offenders, fset.Position(lit.Pos()).String())
				}
				return true
			})
			return nil
		}); err != nil {
			t.Fatalf("scan %s: %v", root, err)
		}
	}
	if len(offenders) > 0 {
		t.Fatalf("em dash (U+2014) found in %d user-facing string literal(s); recast to commas/colons/periods/parens (never a hyphen):\n  %s",
			len(offenders), strings.Join(offenders, "\n  "))
	}
}
