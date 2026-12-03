package pipeline

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestSummaryFieldSink_EveryWrittenKeyIsRecorded is the gate for a whole CLASS of silent
// instrumentation loss.
//
// turndiag.TurnDiagnosticsRecorder.SetSummaryField and IncrementSummaryCounter dispatch on a string key through
// a switch with NO default case. An unrecognized key is therefore discarded without a compile error, a
// log line, or a test failure -- the call looks like instrumentation and records nothing.
//
// This is not hypothetical. Before this gate existed, three keys were written on every single turn and
// persisted nowhere: request_tool_schema_tokens, request_assembled_tokens and request_tool_schemas_json.
// The first two were added specifically so that "a context-window overflow (dominated by the tool
// preamble, not the conversation) is provable from recorded state instead of inferred" -- and the
// release then carried an undiagnosable context overflow, because the two figures the diagnosis needed
// had never been written to the database at all.
//
// The reason nothing caught it: the observer test doubles (internal/agent, internal/llm) implement
// SetSummaryField as a plain map assignment, so they accept any key. Every test asserting through a
// double passed. A double more permissive than the production sink turns a persistence bug green.
//
// Rule 14 says instrumentation ships with the change. A key that reaches a switch which does not handle
// it is not instrumentation, so this gate makes the mismatch a build failure instead of a discovery
// during the next incident.
func TestSummaryFieldSink_EveryWrittenKeyIsRecorded(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	written := map[string][]string{} // method -> keys
	sites := 0
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "vendor", "testdata", "node_modules", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		// Test files are excluded deliberately: a test may legitimately probe an unhandled key to
		// prove it is rejected. Production call sites are the ones that must land somewhere.
		if strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		file, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			return nil // not our job to police unparseable files; the compiler does that
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			method := sel.Sel.Name
			if method != "SetSummaryField" && method != "IncrementSummaryCounter" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				// A computed key cannot be checked statically. Fail loudly rather than let a
				// dynamic key become the hole this gate was built to close.
				t.Errorf("%s: %s called with a non-literal key; this gate cannot verify it reaches the sink",
					relTo(root, fset.Position(call.Pos()).String()), method)
				return true
			}
			key, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				return true
			}
			sites++
			written[method] = append(written[method], key)
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
	// If the walk finds nothing, the gate is vacuous and would pass forever. Fail instead.
	if sites == 0 {
		t.Fatal("found no SetSummaryField/IncrementSummaryCounter call sites; the gate is not looking at the code")
	}

	for _, method := range []string{"SetSummaryField", "IncrementSummaryCounter"} {
		handled := handledSummaryKeys(t, filepath.Join(root, "internal", "pipeline", "turndiag", "turn_diagnostics.go"), method)
		if len(handled) == 0 {
			t.Fatalf("could not read the handled key set for %s; the gate cannot verify anything", method)
		}
		var dropped []string
		for _, key := range written[method] {
			if !handled[key] {
				dropped = append(dropped, key)
			}
		}
		if len(dropped) > 0 {
			sort.Strings(dropped)
			t.Errorf("%s is called with keys the recorder discards: %s\n"+
				"Each of these looks like instrumentation and records NOTHING (the switch has no default). "+
				"Either add a case plus a persisted field, or remove the call.",
				method, strings.Join(uniqueStrings(dropped), ", "))
		}
	}
}

// handledSummaryKeys returns the case-clause keys of the switch inside the named recorder method.
func handledSummaryKeys(t *testing.T, path, method string) map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	handled := map[string]bool{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != method || fn.Recv == nil {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			clause, ok := n.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, expr := range clause.List {
				lit, ok := expr.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				if key, err := strconv.Unquote(lit.Value); err == nil {
					handled[key] = true
				}
			}
			return true
		})
	}
	return handled
}

func relTo(root, pos string) string {
	return strings.TrimPrefix(strings.TrimPrefix(pos, root), "/")
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
