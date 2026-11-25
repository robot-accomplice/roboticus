// Call-site fitness checks. They use go/types, so a call is found by what
// it resolves to, not by how the source spells it: a renamed receiver, a
// local interface or a request built in another function cannot hide it.
package archfitness

import (
	"go/ast"
	"go/types"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/tools/go/packages"
)

// offPipelineMarker is the source-side counterpart to the ARCHITECTURE.md
// off-pipeline LLM caller registry. A file that calls an LLM Complete method
// outside the guarded agent executor must carry it in a comment.
const offPipelineMarker = "APPROVED OFF-PIPELINE LLM CALLER"

const (
	llmPkg      = module + "/internal/llm"
	pipelinePkg = module + "/internal/pipeline"
	routesPkg   = module + "/internal/api/routes"
	agentPkg    = module + "/internal/agent"
)

var (
	typedOnce sync.Once
	typedPkgs []*packages.Package
	typedErr  error
)

func loadTyped(t *testing.T) []*packages.Package {
	t.Helper()
	typedOnce.Do(func() {
		cfg := &packages.Config{
			Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax |
				packages.NeedTypes | packages.NeedTypesInfo | packages.NeedDeps | packages.NeedImports,
			Dir: repoRoot(),
		}
		typedPkgs, typedErr = packages.Load(cfg, module+"/internal/...", module+"/cmd/...")
		if typedErr == nil {
			var errs []string
			for _, p := range typedPkgs {
				for _, e := range p.Errors {
					errs = append(errs, e.Error())
				}
			}
			if len(errs) > 0 {
				typedErr = &loadError{errs}
			}
		}
		if typedErr == nil {
			typedErr = recordSourceInputs(repoRoot())
		}
	})
	if typedErr != nil {
		t.Fatal(typedErr)
	}
	return typedPkgs
}

type loadError struct{ errs []string }

func (e *loadError) Error() string { return "package load errors:\n" + strings.Join(e.errs, "\n") }

// callSite is one resolved method call.
type callSite struct {
	pkg      *packages.Package
	file     *ast.File
	pos      string
	callee   *types.Func
	receiver types.Type // the enclosing function's receiver, nil for a plain func
}

// methodCalls returns every call in pkgs whose callee is a method and for
// which match returns true.
func methodCalls(pkgs []*packages.Package, match func(*types.Func) bool) []callSite {
	var out []callSite
	for _, p := range pkgs {
		for _, f := range p.Syntax {
			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				var recv types.Type
				if fn.Recv != nil && len(fn.Recv.List) > 0 {
					recv = p.TypesInfo.TypeOf(fn.Recv.List[0].Type)
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					sel, ok := call.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					callee, ok := p.TypesInfo.Uses[sel.Sel].(*types.Func)
					if !ok || callee.Type().(*types.Signature).Recv() == nil || !match(callee) {
						return true
					}
					out = append(out, callSite{
						pkg: p, file: f, callee: callee, receiver: recv,
						pos: p.Fset.Position(call.Pos()).String(),
					})
					return true
				})
			}
		}
	}
	return out
}

// sameSignature reports whether fn has the parameter and result types of
// want, ignoring the receiver. A local interface that wraps llm.Completer
// matches; an unrelated method that shares the name does not.
func sameSignature(fn, want *types.Func) bool {
	a, b := fn.Type().(*types.Signature), want.Type().(*types.Signature)
	return types.Identical(a.Params(), b.Params()) && types.Identical(a.Results(), b.Results())
}

func lookupMethod(t *testing.T, pkgs []*packages.Package, pkgPath, typeName, method string) *types.Func {
	t.Helper()
	for _, p := range pkgs {
		if p.PkgPath != pkgPath {
			continue
		}
		obj := p.Types.Scope().Lookup(typeName)
		if obj == nil {
			t.Fatalf("%s.%s not found — update the check to match the code", pkgPath, typeName)
		}
		m, _, _ := types.LookupFieldOrMethod(obj.Type(), true, p.Types, method)
		fn, ok := m.(*types.Func)
		if !ok {
			t.Fatalf("%s.%s has no method %s — update the check to match the code", pkgPath, typeName, method)
		}
		return fn
	}
	t.Fatalf("package %s not loaded", pkgPath)
	return nil
}

func hasMarker(f *ast.File) bool {
	for _, cg := range f.Comments {
		if strings.Contains(cg.Text(), offPipelineMarker) {
			return true
		}
	}
	return false
}

// isAgentLoop reports whether t is agent.Loop or *agent.Loop: the guarded
// executor that the pipeline drives.
func isAgentLoop(t types.Type) bool {
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == agentPkg && named.Obj().Name() == "Loop"
}

func relPos(pos string) string {
	root, _ := filepath.Abs(repoRoot())
	return strings.TrimPrefix(filepath.ToSlash(strings.TrimPrefix(pos, root)), "/")
}

// TestCalls_DirectLLMCallersAreMarked enforces the off-pipeline LLM caller
// registry. Every call to an llm.Completer.Complete-shaped method outside
// internal/llm must be in the guarded agent executor (methods of agent.Loop)
// or in a file that carries offPipelineMarker. Inside internal/pipeline a new
// unmarked caller is a new per-turn model round trip, so it fails too.
func TestCalls_DirectLLMCallersAreMarked(t *testing.T) {
	pkgs := loadTyped(t)
	complete := lookupMethod(t, pkgs, llmPkg, "Completer", "Complete")
	calls := methodCalls(pkgs, func(fn *types.Func) bool {
		return fn.Name() == complete.Name() && sameSignature(fn, complete)
	})

	var inPipeline, inLoop int
	for _, c := range calls {
		switch {
		case under(c.pkg.PkgPath, llmPkg):
			continue // internal/llm owns Complete.
		case c.receiver != nil && isAgentLoop(c.receiver):
			inLoop++
			continue // the guarded inference path, not an exemption.
		}
		if under(c.pkg.PkgPath, pipelinePkg) {
			inPipeline++
		}
		if !hasMarker(c.file) {
			t.Errorf("%s calls LLM Complete directly but the file has no %q marker — "+
				"document it in the ARCHITECTURE.md off-pipeline LLM caller registry or move it behind pipeline.RunPipeline()",
				relPos(c.pos), offPipelineMarker)
		}
	}
	// Prove the sweep sees real calls. If either count is zero the matcher
	// no longer matches the code and the check passes vacuously.
	if inLoop == 0 {
		t.Fatal("found no Complete call in the agent.Loop executor — the matcher is matching nothing; update it to match the code")
	}
	if inPipeline == 0 {
		t.Fatal("found no direct Complete caller under internal/pipeline — the matcher is matching nothing; update it to match the code")
	}
}

// TestCalls_RoutesUseRunPipeline keeps one pipeline entry point for route
// handlers. A route must call pipeline.RunPipeline, never a Runner.Run-shaped
// method, so instrumentation and decoration in RunPipeline always apply.
func TestCalls_RoutesUseRunPipeline(t *testing.T) {
	pkgs := loadTyped(t)
	run := lookupMethod(t, pkgs, pipelinePkg, "Runner", "Run")
	calls := methodCalls(pkgs, func(fn *types.Func) bool {
		return fn.Name() == run.Name() && sameSignature(fn, run)
	})
	inPipeline := 0
	for _, c := range calls {
		if under(c.pkg.PkgPath, routesPkg) {
			t.Errorf("%s calls %s directly — use pipeline.RunPipeline(...) instead", relPos(c.pos), c.callee.FullName())
		}
		if c.pkg.PkgPath == pipelinePkg {
			inPipeline++
		}
	}
	// RunPipeline itself calls Runner.Run. If the matcher misses that call,
	// it would miss one in routes too.
	if inPipeline == 0 {
		t.Fatal("found no Runner.Run call in internal/pipeline (RunPipeline makes one) — the matcher is matching nothing; update it to match the code")
	}
}
