package daemon

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestBootPhase_UsesBootAdvisoryNotRawLog fails the build when a boot-phase advisory is written into
// the logger that boot switches off.
//
// THE DEFECT THIS CLOSES (KOP-155 (#392), and its recurrence): daemon boot runs under
// `defer core.SuppressLogging()()`, so a log.Warn issued during boot reaches NOBODY. bootAdvisory
// exists for this: it prints a styled line immediately and queues the structured event to be re-logged
// after the suppressor unwinds. The fix was applied to the sites the author was looking at and MISSED
// its siblings -- a Telegram token misconfiguration, stranded delivery-queue recovery, and the
// "enabled but NOT wired" channel summary were still discarded on every boot, and it read as fixed
// because an identical call twenty lines away had been converted.
//
// The rule is decidable, which is what makes it gateable: a method on *daemonBuilder runs during the
// build phase, inside the suppression window. Free functions in the same files may be runtime callers,
// so they are deliberately out of scope -- converting those would print to stderr at runtime, which is
// a different bug. This enumerates the class from the AST instead of from a reviewer's grep.
func TestBootPhase_UsesBootAdvisoryNotRawLog(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}

	var violations []string
	builderMethods := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", path, perr)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) == 0 || fn.Body == nil {
				continue
			}
			recv := fn.Recv.List[0].Type
			if star, isStar := recv.(*ast.StarExpr); isStar {
				recv = star.X
			}
			id, isIdent := recv.(*ast.Ident)
			if !isIdent || id.Name != "daemonBuilder" {
				continue
			}
			builderMethods++
			// Walk the body for log.Warn()/log.Error() chains. A bootAdvisory closure is exempt:
			// re-logging the structured event inside it is exactly the intended pattern.
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, isCall := n.(*ast.CallExpr)
				if !isCall {
					return true
				}
				if isBootAdvisoryCall(call) {
					return false // its closure re-logs on purpose
				}
				if sel, isSel := call.Fun.(*ast.SelectorExpr); isSel {
					pkg, isPkg := sel.X.(*ast.Ident)
					if isPkg && pkg.Name == "log" && (sel.Sel.Name == "Warn" || sel.Sel.Name == "Error") {
						violations = append(violations, fset.Position(call.Pos()).String()+
							"  ("+fn.Name.Name+" -> log."+sel.Sel.Name+")")
					}
				}
				return true
			})
		}
	}

	if builderMethods == 0 {
		t.Fatal("found no *daemonBuilder methods; this gate has stopped testing anything")
	}
	sort.Strings(violations)
	if len(violations) > 0 {
		t.Errorf("boot-phase advisories written into the suppressed logger (%d):\n  %s\n\n"+
			"daemon boot runs under core.SuppressLogging, so these reach nobody. Wrap each in\n"+
			"bootAdvisory(\"operator-facing line\", func(){ log.Warn()... }) so the operator sees it now\n"+
			"and the structured event is re-logged after the suppressor unwinds.",
			len(violations), strings.Join(violations, "\n  "))
	}
}

// isBootAdvisoryCall reports whether a call is bootAdvisory(...), whose closure legitimately logs.
func isBootAdvisoryCall(call *ast.CallExpr) bool {
	id, ok := call.Fun.(*ast.Ident)
	return ok && id.Name == "bootAdvisory"
}
