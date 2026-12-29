package redact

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

// repoRoot walks up to the module root so the gate enumerates the REAL tree rather than a list
// someone remembered to update. A registry checked against another hand-written list would inherit
// the exact staleness it exists to prevent.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

// callerOfSink is one discovered crossing: the enclosing function that calls a ContentSink.
type callerOfSink struct{ sink, caller, file string }

// findSinkCallers parses every non-test .go file under internal/ and cmd/ and reports each function
// that calls one of the ContentSinks. This is the enumeration the whole gate rests on.
func findSinkCallers(t *testing.T) []callerOfSink {
	t.Helper()
	root := repoRoot(t)
	sinks := make(map[string]bool, len(ContentSinks))
	for _, s := range ContentSinks {
		sinks[s] = true
	}

	var found []callerOfSink
	for _, sub := range []string{"internal", "cmd"} {
		_ = filepath.Walk(filepath.Join(root, sub), func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			fset := token.NewFileSet()
			f, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				return nil
			}
			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					sel, ok := call.Fun.(*ast.SelectorExpr)
					name := ""
					if ok {
						name = sel.Sel.Name
					} else if id, isID := call.Fun.(*ast.Ident); isID {
						name = id.Name
					}
					if !sinks[name] {
						return true
					}
					// The sink's own definition file legitimately calls helpers of the same name in
					// some cases; what matters is the CALLER identity, recorded below.
					found = append(found, callerOfSink{
						sink:   name,
						caller: qualifiedName(fn),
						file:   strings.TrimPrefix(path, root+"/"),
					})
					return true
				})
			}
			return nil
		})
	}
	return found
}

// qualifiedName renders "Receiver.Method" or "Function" to match the registry's Caller field.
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

// THE GATE. Every function that hands content to a sink must declare how that content is handled.
//
// An UNCLASSIFIED crossing is the failure this exists to catch: it looks exactly like a safe one at
// a glance, which is the property that let three separate redaction gaps ship in this codebase.
// Being honestly recorded as a GAP passes; being silently absent does not.
func TestContentBoundary_EveryCrossingIsClassified(t *testing.T) {
	classified := make(map[string]bool, len(ContentBoundaries))
	for _, s := range ContentBoundaries {
		classified[s.Sink+"|"+s.Caller] = true
	}

	seen := map[string]string{}
	for _, c := range findSinkCallers(t) {
		key := c.sink + "|" + c.caller
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = c.file
	}

	var unclassified []string
	for key, file := range seen {
		if !classified[key] {
			unclassified = append(unclassified, key+"  ("+file+")")
		}
	}
	sort.Strings(unclassified)
	if len(unclassified) > 0 {
		t.Errorf("these content crossings are unclassified in ContentBoundaries:\n  %s\n\n"+
			"Externally-derived content reaching durable storage or model context must declare how it is\n"+
			"handled: redacted here, redacted at a NAMED upstream site, framework-authored, or an honest\n"+
			"GAP with the issue tracking it. An unclassified crossing is indistinguishable from a safe one,\n"+
			"which is exactly how three redaction gaps shipped.",
			strings.Join(unclassified, "\n  "))
	}
}

// A registry entry for a crossing that no longer exists inflates apparent coverage and can hide a
// real one: a renamed caller shows up as unclassified above while its stale entry still claims to
// describe something.
func TestContentBoundary_NoStaleEntries(t *testing.T) {
	resolved := map[string]bool{}
	for _, c := range findSinkCallers(t) {
		resolved[c.sink+"|"+c.caller] = true
	}
	var stale []string
	for _, s := range ContentBoundaries {
		if !resolved[s.Sink+"|"+s.Caller] {
			stale = append(stale, s.Sink+"|"+s.Caller)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Errorf("ContentBoundaries describes crossings that no longer exist: %s", strings.Join(stale, ", "))
	}
}

// A classification must carry a reason that does its job. "Handled elsewhere" with no named site is
// how a gap hides behind a claim nobody can check: the assertion becomes unfalsifiable.
func TestContentBoundary_ReasonsAreFalsifiable(t *testing.T) {
	for _, s := range ContentBoundaries {
		if len(strings.TrimSpace(s.Reason)) < 40 {
			t.Errorf("%s|%s: reason is too thin to check (%q)", s.Sink, s.Caller, s.Reason)
		}
		switch s.Class {
		case BoundaryUpstream:
			// Must name where. A bare "already redacted" cannot be verified or maintained.
			if !strings.ContainsAny(s.Reason, ".(") {
				t.Errorf("%s|%s: BoundaryUpstream must NAME the upstream site, got %q", s.Sink, s.Caller, s.Reason)
			}
		case BoundaryGap:
			// Must name the issue, or the gap is a shrug rather than tracked work.
			if !strings.Contains(s.Reason, "#") {
				t.Errorf("%s|%s: a GAP must reference the issue tracking it, got %q", s.Sink, s.Caller, s.Reason)
			}
		}
	}
}

// THE RATCHET. Known-unredacted crossings may only decrease. A new one must force a deliberate edit
// and a conversation rather than sliding through as one more line in a diff.
func TestContentBoundary_GapsDoNotGrow(t *testing.T) {
	gaps := BoundaryGaps()
	if len(gaps) > KnownBoundaryGaps {
		var names []string
		for _, g := range gaps {
			names = append(names, g.Sink+"|"+g.Caller)
		}
		sort.Strings(names)
		t.Errorf("unredacted content crossings INCREASED: %d, ratchet allows %d.\n  %s\n\n"+
			"Route the new crossing through redaction, or justify raising KnownBoundaryGaps deliberately.",
			len(gaps), KnownBoundaryGaps, strings.Join(names, ", "))
	}
	if len(gaps) < KnownBoundaryGaps {
		t.Errorf("coverage IMPROVED to %d gaps (ratchet says %d): lower KnownBoundaryGaps to %d so the gain is locked in",
			len(gaps), KnownBoundaryGaps, len(gaps))
	}
}
