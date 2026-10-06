package main

// slop_dead_exports_test.go — class 1 (DEAD ON ARRIVAL), for the symbols staticcheck structurally
// cannot report.
//
// `staticcheck -unused` treats an EXPORTED symbol as potentially consumed by another module, so it
// never reports one. For `internal/` that assumption is always false: nothing outside this module
// can import it, so an exported symbol with no in-tree reference is dead, full stop. That blind spot
// hid eight fully-formed types — JSON tags, doc comments, one under a section header announcing a
// subsystem — each of which read as capability and was referenced nowhere (KOP-130 (#364)).
//
// It is a companion to the inert-test detector, not a duplicate: that one asks whether a test can
// fail, this one asks whether a symbol is reached at all.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strings"
	"testing"
)

// knownDeadExports is the RATCHET, and it is EMPTY.
//
// It was seeded at 34 -- the population this detector found beyond the eight named in KOP-130 (#364) -- and
// burned to zero in the same release rather than carried. Every one was deleted: none turned out to
// be a capability worth wiring, and one (ZeroizePrivateKey) turned out to be a SECURITY function
// that had never run, which is the argument for the detector rather than for the ratchet.
//
// An entry here would be an exported symbol nothing reaches, kept deliberately, and it needs a
// reason in the same diff. "Something might use it later" is how all 42 arrived.
var knownDeadExports = map[string]struct{}{}

// exportedDeclSites collects exported top-level type and func declarations under internal/ and cmd/.
// Methods are excluded: a method is reached through its receiver's interface or via an embedding, and
// deciding that statically is a different and much less certain analysis than this one.
func exportedDeclSites(t *testing.T, files []string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, path := range files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			continue
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.IsExported() {
					out[d.Name.Name] = relPath(t, path)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if ok && ts.Name.IsExported() {
						out[ts.Name.Name] = relPath(t, path)
					}
				}
			}
		}
	}
	return out
}

// TestSlopAudit_NoDeadExportedSymbols reports exported symbols under internal/ and cmd/ that nothing
// in the tree references.
//
// A reference is any identifier occurrence outside the declaration itself. Two things are
// deliberately NOT counted:
//
//   - comment text, because describing a symbol is not using it. Eight dead types survived partly on
//     the strength of their own doc comments.
//   - compile-time satisfaction assertions (`var _ Iface = (*T)(nil)`), because they are the exact
//     shape that made stage_deps.go read as live from every angle a tool could take: a file that
//     declares an interface, declares the accessors to satisfy it, then asserts its own satisfaction
//     is a closed loop (KOP-129 (#363)).
//
// Test files DO count as references. A type used only by tests is over-tested rather than dead, and
// calling that a defect here would push the next author to delete the test instead of the type.
func TestSlopAudit_NoDeadExportedSymbols(t *testing.T) {
	t.Parallel()

	prod := slopGoFiles(t, false)
	all := append(append([]string{}, prod...), slopGoFiles(t, true)...)
	decls := exportedDeclSites(t, prod)

	// One pass over every file, counting identifier occurrences with comments already dropped by the
	// parser and satisfaction assertions skipped explicitly.
	refs := map[string]int{}
	declLine := map[string]token.Pos{}
	for _, path := range all {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			continue
		}
		// Record where each declaration sits so its own name does not count as a use of itself.
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.IsExported() {
					declLine[d.Name.Name] = d.Name.Pos()
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name.IsExported() {
						declLine[ts.Name.Name] = ts.Name.Pos()
					}
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			// Skip the whole `var _ Iface = (*T)(nil)` form.
			if gd, ok := n.(*ast.GenDecl); ok {
				for _, spec := range gd.Specs {
					vs, isVar := spec.(*ast.ValueSpec)
					if !isVar || len(vs.Names) != 1 || vs.Names[0].Name != "_" {
						continue
					}
					return false
				}
			}
			id, ok := n.(*ast.Ident)
			if !ok || !id.IsExported() {
				return true
			}
			if pos, isDecl := declLine[id.Name]; isDecl && pos == id.Pos() {
				return true // the declaration naming itself
			}
			refs[id.Name]++
			return true
		})
	}

	var dead []string
	for name, site := range decls {
		if refs[name] > 0 {
			continue
		}
		entry := site + ": " + name
		if _, known := knownDeadExports[entry]; known {
			continue
		}
		dead = append(dead, entry)
	}
	sort.Strings(dead)

	if len(dead) > 0 {
		t.Errorf("exported symbols under internal/ or cmd/ that NOTHING in this tree references:\n  %s\n\n"+
			"Nothing outside this module can import internal/, so an exported symbol with no in-tree\n"+
			"reference is dead -- and `staticcheck -unused` will never say so, because it assumes an\n"+
			"exported symbol may have an external consumer. Delete it, or wire it and let the wiring\n"+
			"be the reference.", strings.Join(dead, "\n  "))
	}
}
