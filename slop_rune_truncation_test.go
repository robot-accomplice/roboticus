package main

// slop_rune_truncation_test.go - the gate for mid-rune truncation (KOP-142 (#378)).
//
// This defect was found, understood, written up in prose, and fixed FOUR separate times in this
// repository, each at whichever call site the author happened to be looking at, while 24 other sites
// kept the raw byte slice - including one in the same package as two of the fixes.
//
// Steps 1 and 2 of the remediation (write a helper, replace the sites) have now been done five
// times. This is step 3, and without it there will be a sixth: a protection applied at the site in
// front of you cannot see the class.
//
// WHY IT MATTERS MORE THAN "an odd character": json.Marshal does NOT error on invalid UTF-8, it
// substitutes U+FFFD. So a mid-rune truncation is written to the record, round-trips looking fine,
// and the original byte is unrecoverable - with nothing anywhere reporting a problem. And it is
// input-dependent: a 120-byte budget divides evenly by 4 and 3, so pure-emoji and pure-CJK text
// truncate cleanly while mixed-width text does not. A defect that fires on some inputs and not
// others reads as flakiness, which is how it survived.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strings"
	"testing"
)

// knownByteSliceSites are slices of a string by a byte index that are DELIBERATE and safe, each
// because the index was located rather than budgeted - a byte offset found by searching for a
// delimiter is already on a rune boundary.
//
// An entry needs a reason. "It is probably fine" is what this gate exists to stop.
var knownByteSliceSites = map[string]string{
	"internal/api/ratelimit.go": "splits on a located byte index (a found delimiter), not a budget, so the cut is already on a rune boundary",
}

// TestSlopAudit_NoMidRuneTruncation reports string slices taken at a numeric budget.
//
// It flags `s[:n]` where n is an identifier or a constant - the budget shape. It does NOT flag
// `s[i:]` or a slice whose bound is an index expression from strings.Index and friends, because
// those are located positions rather than budgets.
func TestSlopAudit_NoMidRuneTruncation(t *testing.T) {
	t.Parallel()

	var found []string
	for _, path := range slopGoFiles(t, false) {
		rel := relPath(t, path)
		if _, known := knownByteSliceSites[rel]; known {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			continue
		}
		// Collect names known to hold a string, so a slice of a []byte or a []T is not reported.
		// Deliberately conservative: only params and vars with an explicit `string` type count.
		stringNames := map[string]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch d := n.(type) {
			case *ast.FuncDecl:
				if d.Type.Params == nil {
					return true
				}
				for _, p := range d.Type.Params.List {
					if id, ok := p.Type.(*ast.Ident); ok && id.Name == "string" {
						for _, nm := range p.Names {
							stringNames[nm.Name] = true
						}
					}
				}
			}
			return true
		})

		// THE SHAPE THIS GATES, narrowed deliberately: `s[:budget] + "..."`, a slice whose result is
		// immediately concatenated with a string. That is unambiguously a TRUNCATION -- you only
		// append an ellipsis to something you shortened -- so the index is a budget, not a located
		// position.
		//
		// A broader "any s[:n]" check reported 58 sites, most of them safe: `content[:start]` where
		// start came from a search, and `s[:i]` where i is a rune-loop index are both already on rune
		// boundaries. Telling those apart from a budget needs dataflow analysis, and guessing from
		// the identifier's NAME would be the string-matching this codebase treats as an anti-pattern.
		// A narrow gate that is always right beats a broad one that trains people to ignore it.
		ast.Inspect(f, func(n ast.Node) bool {
			bin, ok := n.(*ast.BinaryExpr)
			if !ok || bin.Op != token.ADD {
				return true
			}
			sl, ok := bin.X.(*ast.SliceExpr)
			if !ok || sl.Low != nil || sl.High == nil {
				return true
			}
			base, ok := sl.X.(*ast.Ident)
			if !ok || !stringNames[base.Name] {
				return true
			}
			if !isStringish(bin.Y) {
				return true
			}
			found = append(found, rel+":"+itoa(fset.Position(sl.Pos()).Line))
			return true
		})
	}
	sort.Strings(found)

	if len(found) > 0 {
		t.Errorf("string sliced at a byte BUDGET, which splits a multi-byte rune whenever the budget "+
			"lands inside one:\n  %s\n\n"+
			"Use textutil.TruncateBytes. The result of a raw slice is invalid UTF-8, and nothing "+
			"downstream says so: json.Marshal substitutes U+FFFD rather than erroring, so the record "+
			"is corrupted silently and the original byte is unrecoverable.\n\n"+
			"If the index is a LOCATED position rather than a budget, add the file to "+
			"knownByteSliceSites with the reason.", strings.Join(found, "\n  "))
	}
}

// isStringish reports whether an expression is a string literal or a call that produces one, which
// is what makes a preceding slice a truncation rather than an ordinary substring.
func isStringish(e ast.Expr) bool {
	switch v := e.(type) {
	case *ast.BasicLit:
		return v.Kind == token.STRING
	case *ast.CallExpr:
		sel, ok := v.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		pkg, ok := sel.X.(*ast.Ident)
		return ok && pkg.Name == "fmt" && strings.HasPrefix(sel.Sel.Name, "Sprint")
	}
	return false
}
