package bundledsidecar

import (
	"go/ast"
	"go/token"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ─── the nine checks ────────────────────────────────────────────────────────────────────────────

// checkOneName is requirement 1, and it is the strictest check here because it is the one that was
// already violated three times over. It reads every string literal in production source and
// requires every occurrence of the friendly name to be THE declaration the registry names. A second
// literal fails even when a drift test holds it equal, because a drift test proves the copies agree
// today and does nothing about the copy existing.
func checkOneName(t *testing.T, prod []parsedFile, s Sidecar, ev Evidence) {
	t.Helper()
	if len(ev.Symbols) != 1 {
		t.Fatalf("%s/%s: requirement 1 needs exactly one declaring symbol, got %d", s.ID, s.Role, len(ev.Symbols))
	}
	want := ev.Symbols[0]

	declPositions := map[token.Pos]bool{}
	declared := false
	for _, f := range filesIn(prod, want.Pkg) {
		for _, decl := range f.file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || (gen.Tok != token.CONST && gen.Tok != token.VAR) {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if name.Name != want.Name || i >= len(vs.Values) {
						continue
					}
					lit, isLit := vs.Values[i].(*ast.BasicLit)
					if !isLit || lit.Kind != token.STRING {
						continue
					}
					value, err := strconv.Unquote(lit.Value)
					if err != nil || value != s.Name {
						continue
					}
					declared = true
					declPositions[lit.Pos()] = true
				}
			}
		}
	}
	if !declared {
		t.Errorf("%s/%s: %s does not declare the friendly name %q as a string literal; the contract's single source of truth is missing",
			s.ID, s.Role, want, s.Name)
		return
	}

	var copies []string
	for _, f := range prod {
		ast.Inspect(f.file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING || declPositions[lit.Pos()] {
				return true
			}
			value, err := strconv.Unquote(lit.Value)
			if err != nil || !strings.Contains(value, s.Name) {
				return true
			}
			copies = append(copies, f.fset.Position(lit.Pos()).String()+": "+lit.Value)
			return true
		})
	}
	sort.Strings(copies)
	if len(copies) > 0 {
		t.Errorf("%s/%s: the friendly name %q is written as a literal in %d place(s) besides %s:\n  %s\n\n"+
			"Derive them from the one declaration instead. A mirror plus a drift test is the defect, not the fix: "+
			"the drift test proves the copies agree today and does nothing about the copy existing.",
			s.ID, s.Role, s.Name, len(copies), want, strings.Join(copies, "\n  "))
	}
}

// pinFields are the fields a spec must declare to pin an artifact by bytes. Repo+File say WHICH
// file, SHA256 is the tamper-evidence control, and Revision-or-URL is how the bytes are located.
var pinFields = []string{"Repo", "File", "SHA256"}

// checkPinnedArtifact is requirement 2: the named spec type carries the byte pin. A spec without
// SHA256 is "whatever was there", which is how a chat host came to serve a floor model.
func checkPinnedArtifact(t *testing.T, prod []parsedFile, s Sidecar, ev Evidence) {
	t.Helper()
	if len(ev.Symbols) != 1 {
		t.Fatalf("%s/%s: requirement 2 needs exactly one spec type, got %d", s.ID, s.Role, len(ev.Symbols))
	}
	sym := ev.Symbols[0]
	fields := map[string]bool{}
	found := false
	for _, f := range filesIn(prod, sym.Pkg) {
		ast.Inspect(f.file, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok || ts.Name.Name != sym.Name {
				return true
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				return true
			}
			found = true
			for _, field := range st.Fields.List {
				for _, name := range field.Names {
					fields[name.Name] = true
				}
			}
			return true
		})
	}
	if !found {
		t.Errorf("%s/%s: pinned-artifact spec type %s does not exist", s.ID, s.Role, sym)
		return
	}
	for _, want := range pinFields {
		if !fields[want] {
			t.Errorf("%s/%s: %s does not pin by bytes: no %s field", s.ID, s.Role, sym, want)
		}
	}
	if !fields["Revision"] && !fields["URL"] {
		t.Errorf("%s/%s: %s pins no way to LOCATE the bytes: neither Revision nor URL", s.ID, s.Role, sym)
	}
}

// checkChain walks a callee-first chain and requires every link to be a real call in production
// source, then requires the entry point itself to have a live non-test caller.
//
// This is requirement 3 made executable, and it is the KOP-56 (#289) gate: ProvisionGPUBinary shipped with
// its read side live and nothing ever fetching the artifact, which no unit test of the fetcher
// could notice. Requirement 6 uses the same shape for the same reason - a probe nothing calls
// reports on nothing.
func checkChain(t *testing.T, prod []parsedFile, s Sidecar, req Requirement, ev Evidence) {
	t.Helper()
	for _, chain := range append([][]Symbol{ev.Symbols}, ev.Chains...) {
		checkOneChain(t, prod, s, req, chain)
	}
}

// checkOneChain is checkChain over a single callee-first chain. A sidecar that provisions more than
// one artifact carries one chain per artifact, because a live chain over the model says nothing
// about the engine binary - which is exactly the KOP-56 (#289) shape.
func checkOneChain(t *testing.T, prod []parsedFile, s Sidecar, req Requirement, symbols []Symbol) {
	t.Helper()
	if len(symbols) < 2 {
		t.Fatalf("%s/%s: requirement %s needs a chain of at least callee and caller, got %d symbols",
			s.ID, s.Role, req, len(symbols))
	}
	for i := 0; i < len(symbols)-1; i++ {
		callee, caller := symbols[i], symbols[i+1]
		_, fn, ok := findFunc(prod, caller)
		if !ok {
			t.Errorf("%s/%s [%s]: %s does not exist, so the chain to %s is broken", s.ID, s.Role, req, caller, callee)
			return
		}
		bare := callee.Name
		if idx := strings.LastIndex(bare, "."); idx >= 0 {
			bare = bare[idx+1:]
		}
		if !calleeNames(fn.Body)[bare] {
			t.Errorf("%s/%s [%s]: %s never calls %s; the chain is dead code on a live daemon",
				s.ID, s.Role, req, caller, callee)
			return
		}
	}
	entry := symbols[len(symbols)-1]
	callers := callersOf(prod, entry)
	if len(callers) == 0 {
		t.Errorf("%s/%s [%s]: nothing in production source calls %s, so the whole chain runs only in tests",
			s.ID, s.Role, req, entry)
		return
	}
	t.Logf("%s/%s [%s]: %s <- ... <- %s, called from %s", s.ID, s.Role, req,
		symbols[0], entry, strings.Join(callers, ", "))
}

// checkWired is requirement 5: the coherence validator exists AND something wires it in. A
// validator nobody registered rejects nothing, and reads at a glance exactly like one that does.
func checkWired(t *testing.T, prod []parsedFile, s Sidecar, ev Evidence) {
	t.Helper()
	if len(ev.Symbols) != 1 {
		t.Fatalf("%s/%s: requirement 5 needs exactly one validator symbol, got %d", s.ID, s.Role, len(ev.Symbols))
	}
	sym := ev.Symbols[0]
	if !declaresSymbol(prod, sym) {
		t.Errorf("%s/%s: coherence validator %s does not exist", s.ID, s.Role, sym)
		return
	}
	bare := sym.Name
	if i := strings.LastIndex(bare, "."); i >= 0 {
		bare = bare[i+1:]
	}
	var sites []string
	for _, f := range filesIn(prod, sym.Pkg) {
		for _, decl := range f.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || qualifiedName(fn) == sym.Name {
				continue
			}
			if identNames(fn.Body)[bare] {
				sites = append(sites, f.pkg+"."+qualifiedName(fn))
			}
		}
	}
	if len(sites) == 0 {
		t.Errorf("%s/%s: %s is never referenced outside its own declaration; it validates nothing", s.ID, s.Role, sym)
		return
	}
	sort.Strings(sites)
	t.Logf("%s/%s [%s]: %s wired at %s", s.ID, s.Role, CoherenceValidated, sym, strings.Join(sites, ", "))
}

// mechanicPkg is the maintenance plane. Requirement 8 asks whether it can SEE a sidecar, so the
// reference has to come from here specifically, not from anywhere convenient.
const mechanicPkg = "internal/mechanic"

// checkMechanicCoverage is requirement 8: internal/mechanic references the named witness symbol, so
// the sidecar is visible to the maintenance plane rather than only to its own package.
func checkMechanicCoverage(t *testing.T, prod []parsedFile, s Sidecar, ev Evidence) {
	t.Helper()
	if len(ev.Symbols) != 1 {
		t.Fatalf("%s/%s: requirement 8 needs exactly one witness symbol, got %d", s.ID, s.Role, len(ev.Symbols))
	}
	sym := ev.Symbols[0]
	if !declaresSymbol(prod, sym) {
		t.Errorf("%s/%s: mechanic witness %s does not exist", s.ID, s.Role, sym)
		return
	}
	var sites []string
	for _, f := range filesIn(prod, mechanicPkg) {
		if identNames(f.file)[sym.Name] {
			sites = append(sites, f.path)
		}
	}
	if len(sites) == 0 {
		t.Errorf("%s/%s: no file under %s references %s, so the mechanic cannot see this sidecar",
			s.ID, s.Role, mechanicPkg, sym)
		return
	}
	sort.Strings(sites)
	t.Logf("%s/%s [%s]: seen by %s", s.ID, s.Role, MechanicCoverage, strings.Join(sites, ", "))
}

// skipCalls are the ways a test stops being evidence while still looking like a test.
var skipCalls = []string{"Skip", "Skipf", "SkipNow"}

// checkNamedTests verifies that every test a registry entry leans on still EXISTS and is not
// skipped. This is the honest half of the contract: some requirements are properties of behaviour
// that only running code can prove, so the entry names the proof and the gate pins the proof.
// A named test that was deleted, renamed or turned into a skip stops being evidence, and the
// requirement that leaned on it must go red rather than keep claiming the property.
func checkNamedTests(t *testing.T, tests []parsedFile, s Sidecar, req Requirement, refs []TestRef) {
	t.Helper()
	for _, ref := range refs {
		files := filesIn(tests, ref.Pkg)
		if len(files) == 0 {
			t.Errorf("%s/%s [%s]: package %s has no test files, so %s cannot exist", s.ID, s.Role, req, ref.Pkg, ref)
			continue
		}
		var fn *ast.FuncDecl
		for _, f := range files {
			for _, decl := range f.file.Decls {
				d, ok := decl.(*ast.FuncDecl)
				if ok && d.Recv == nil && d.Name.Name == ref.Name && d.Body != nil {
					fn = d
				}
			}
		}
		if fn == nil {
			t.Errorf("%s/%s [%s]: named proof %s does not exist; the requirement is claimed with nothing behind it",
				s.ID, s.Role, req, ref)
			continue
		}
		calls := calleeNames(fn.Body)
		for _, skip := range skipCalls {
			if calls[skip] || calls["t."+skip] {
				t.Errorf("%s/%s [%s]: named proof %s calls t.%s; a skipped test proves nothing",
					s.ID, s.Role, req, ref, skip)
			}
		}
	}
}
