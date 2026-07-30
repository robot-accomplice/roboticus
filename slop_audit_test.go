package main

// slop_audit_test.go is the MECHANICAL half of the pre-release slop audit.
//
// "Slop" here means the specific residue that accumulates when code is produced quickly and reviewed
// by whoever wrote it: work that looks finished and is not. It is not a style opinion, and this file
// deliberately checks none of the things a linter already covers.
//
// The three classes below are the ones this project has actually shipped, each caught late and each
// by luck rather than by a gate:
//
//  1. DEAD ON ARRIVAL -- a feature built, tested, and never called. The salience ranker had zero
//     production call sites (#331). d.maintenanceScratchpadDistiller was written "for the daemon's
//     maintenance pass" and referenced nowhere (#349). Both had good unit tests. Unit tests cannot
//     see that nobody calls the thing.
//
//  2. TESTS THAT CANNOT FAIL -- a test body with no assertion, or one whose assertions cannot
//     distinguish the fix from the defect. This release found several by mutation, including two the
//     author (me) wrote in the commit that was fixing exactly this class.
//
//  3. UNFINISHED-WORK MARKERS -- TODO/FIXME/HACK/XXX/STUB. The project rule is that these are never
//     committed: do the work now, or file it. A marker is a deferral with no owner and no date.
//
// The JUDGMENT half -- fabricated claims, over-engineering, invented metrics, comment bloat, guards
// that guard nothing -- cannot be mechanised and lives in the `slop-audit` skill. This file exists so
// the mechanical part is not re-litigated by hand every release, not to replace that reading.

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

// slopScanRoots are the trees the audit reads. Generated output, vendored code and the docs tree are
// excluded because a marker or an uncalled helper there means something different.
var slopScanRoots = []string{"internal", "cmd", "scripts"}

// knownUnfinishedMarkers is the RATCHET for class 3. It is zero, and lowering something already at
// zero is not possible -- so this constant exists to make the intent explicit and to give a
// deliberate edit point if a marker is ever genuinely justified. Raising it requires saying why in
// the same diff.
const knownUnfinishedMarkers = 0

var unfinishedMarkerRE = regexp.MustCompile(`(?i)//\s*(TODO|FIXME|HACK|XXX|STUB)\b`)

// TestSlopAudit_NoUnfinishedWorkMarkers enforces the project rule that unfinished-work markers are
// never committed.
//
// A marker is a deferral with no owner, no date and no issue: it reads as tracked work and is not.
// The rule is do it now or file it, and this is what makes the rule true rather than aspirational.
func TestSlopAudit_NoUnfinishedWorkMarkers(t *testing.T) {
	t.Parallel()

	var found []string
	for _, path := range slopGoFiles(t, false) {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			// The exercise-prompt corpus names these markers as SUBJECT MATTER (a benchmark task
			// asks the agent to find them), which is not a marker on this codebase's own work.
			if strings.Contains(line, "marker comments developers leave behind") {
				continue
			}
			if m := unfinishedMarkerRE.FindString(line); m != "" {
				found = append(found, relPath(t, path)+":"+itoa(i+1)+"  "+strings.TrimSpace(line))
			}
		}
	}
	sort.Strings(found)
	if len(found) > knownUnfinishedMarkers {
		t.Errorf("unfinished-work markers committed (%d, ratchet allows %d):\n  %s\n\n"+
			"A marker is a deferral with no owner and no date, and it reads as tracked work. Do the work\n"+
			"now, or file it and reference the issue in a normal comment.",
			len(found), knownUnfinishedMarkers, strings.Join(found, "\n  "))
	}
}

// knownInertTests is the RATCHET for class 2, and it is EMPTY.
//
// The history is worth keeping, because the number moved for two different reasons. The detector's
// first run reported 72. EIGHT of those were its own false positives, in two distinct bugs: it read
// the method name of an assertion call rather than the package qualifier, so every
// `assert.Contains(t, ...)` looked inert; and it collected helper names per FILE, so a test
// delegating to a helper in a sibling file of the same package looked inert too. A ninth category
// was Go's helper-process idiom, which is not a test at all and is now recognised structurally.
//
// True baseline was 64, and all 64 are gone: given real assertions, merged into a sibling that could
// prove what they could not, or deleted where they were redundant with the compiler.
//
// It stays empty. A new entry means someone wrote a green light with nothing behind it, and adding
// one should cost a conversation rather than a line in a diff.
var knownInertTests = map[string]struct{}{}

// TestSlopAudit_NoTestsThatCannotFail catches class 2 at its most basic: a test function whose body
// contains no assertion at all.
//
// It cannot judge whether an assertion is SENSITIVE -- that is what mutation testing is for, and the
// skill requires it on every behavioural claim. What it can do is refuse the degenerate case, which
// is the one that survives review precisely because it looks like coverage: a green test, a real
// name, and nothing that can ever go red.
func TestSlopAudit_NoTestsThatCannotFail(t *testing.T) {
	t.Parallel()

	// Helpers legitimately assert on the caller's behalf, and a test that only calls helpers is
	// fine. So a body counts as asserting if it reaches ANY of these, directly or through a call.
	assertive := map[string]bool{
		"Error": true, "Errorf": true, "Fatal": true, "Fatalf": true,
		"Skip": true, "Skipf": true, "SkipNow": true, "Fail": true, "FailNow": true,
	}

	// Helper names are collected per PACKAGE DIRECTORY, not per file. A test delegating to a helper
	// in a sibling file of the same package IS asserting through it, and scoping this per file
	// reported exactly those as inert on an earlier run of this detector.
	files := slopGoFiles(t, true)
	pkgFuncs := map[string]map[string]bool{}
	for _, path := range files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			continue
		}
		dir := filepath.Dir(path)
		if pkgFuncs[dir] == nil {
			pkgFuncs[dir] = map[string]bool{}
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				pkgFuncs[dir][fn.Name.Name] = true
			}
		}
	}

	var inert []string
	stillInert := map[string]struct{}{}
	for _, path := range files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			continue
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Test") || fn.Recv != nil {
				continue
			}
			if bodyAssertsOrDelegates(fn.Body, assertive, pkgFuncs[filepath.Dir(path)], testingReceiverNames(fn)) {
				continue
			}
			if isHelperProcess(fn.Body) {
				continue
			}
			entry := relPath(t, path) + ": " + fn.Name.Name
			if _, known := knownInertTests[entry]; known {
				stillInert[entry] = struct{}{}
				continue
			}
			inert = append(inert, entry)
		}
	}
	sort.Strings(inert)
	if len(inert) > 0 {
		t.Errorf("NEW tests that contain no assertion and no call that could assert, so they cannot fail:\n  %s\n\n"+
			"A test that cannot go red is not coverage; it is a green light with nothing behind it, and it is\n"+
			"more dangerous than no test because it makes the path look covered. Give it an assertion that\n"+
			"distinguishes the fix from the defect, and mutation-prove that it does.",
			strings.Join(inert, "\n  "))
	}

	// A stale allowlist entry is its own defect: it inflates the apparent backlog, and worse, it
	// keeps a name exempt that no longer needs the exemption -- so a future test reusing that name
	// would be waved through.
	var stale []string
	for entry := range knownInertTests {
		if _, still := stillInert[entry]; !still {
			stale = append(stale, entry)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Errorf("knownInertTests lists tests that now assert, or no longer exist (%d):\n  %s\n\n"+
			"Remove them from the allowlist so the ratchet records the real remaining backlog.",
			len(stale), strings.Join(stale, "\n  "))
	}
}

// bodyAssertsOrDelegates reports whether a test body can fail: it asserts directly, calls a helper
// in the same file (which may assert), or spawns subtests.
// isHelperProcess recognises Go's helper-process idiom: a function with a Test prefix that exists
// only to be re-executed as a SUBPROCESS by another test, gated on an environment variable and
// exiting on its own.
//
// It is not a test and has nothing to assert -- the assertions live in the parent that spawns it and
// reads its output. It carries the Test prefix because `go test -run` is the only way to re-enter
// the test binary at a known symbol, so it cannot be renamed out of the way.
//
// Detected structurally rather than by name: the first statement is an os.Getenv guard that returns
// when the variable is unset, which is what makes the function inert under a normal `go test` run.
// Matching on a name like "TestHelperProcess" would exempt anything a future author chose to call
// that, which is the opposite of what this file is for.
func isHelperProcess(body *ast.BlockStmt) bool {
	// Both shapes in this repo are covered: the guard reading the variable inline
	//   if os.Getenv(helperEnv) != "1" { return }
	// and the guard reading a variable assigned just above it
	//   mode := os.Getenv("GO_PROC_HELPER"); if mode == "" { return }
	// so the scan covers the opening statements rather than only the first.
	const lead = 2
	sawGetenv, sawGuardReturn := false, false
	for i, stmt := range body.List {
		if i >= lead {
			break
		}
		ast.Inspect(stmt, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Getenv" {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "os" {
				sawGetenv = true
			}
			return true
		})
		if ifStmt, ok := stmt.(*ast.IfStmt); ok && ifStmt.Body != nil && len(ifStmt.Body.List) == 1 {
			if _, isReturn := ifStmt.Body.List[0].(*ast.ReturnStmt); isReturn {
				sawGuardReturn = true
			}
		}
	}
	return sawGetenv && sawGuardReturn
}

// hasAssertPrefix reports whether an identifier names an assertion helper or an assertion library.
func hasAssertPrefix(name string) bool {
	n := strings.ToLower(name)
	for _, p := range []string{"assert", "require", "expect", "should", "must"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// bodyAssertsOrDelegates reports whether a test body can fail: it asserts directly, calls an
// assertion library, or delegates to a helper in its own package.
//
// It is deliberately GENEROUS about delegation -- any package-local call clears the test -- because
// a false positive here accuses a real test of being fake, which is worse than missing one. The
// judgment half of the audit is what catches an assertion that exists but cannot distinguish the fix
// from the defect; this only refuses the degenerate case.
// identName returns the identifier a selector was reached through ("t" in t.Run), or "" when the
// receiver is any more complex expression.
func identName(x ast.Expr) string {
	if id, ok := x.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// testingReceiverNames collects the names bound to a *testing.T/B/M/F in this test -- its own
// parameter, plus the parameters of every closure inside it, so a subtest written as
// func(sub *testing.T) is recognised under whatever name it chose.
//
// It exists because "Run" is an ordinary method name. Without knowing which identifiers are
// testing handles, the detector cannot tell t.Run (which can fail a test) from pipe.Run (which
// cannot), and it accepted the second as proof of the first.
func testingReceiverNames(fn *ast.FuncDecl) map[string]bool {
	names := map[string]bool{}
	collect := func(params *ast.FieldList) {
		if params == nil {
			return
		}
		for _, field := range params.List {
			star, ok := field.Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			sel, ok := star.X.(*ast.SelectorExpr)
			if !ok || identName(sel.X) != "testing" {
				continue
			}
			switch sel.Sel.Name {
			case "T", "B", "M", "F":
				for _, id := range field.Names {
					names[id.Name] = true
				}
			}
		}
	}
	collect(fn.Type.Params)
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok {
			collect(lit.Type.Params)
		}
		return true
	})
	return names
}

func bodyAssertsOrDelegates(body *ast.BlockStmt, assertive map[string]bool, localFuncs map[string]bool, testingReceiver map[string]bool) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fn := call.Fun.(type) {
		case *ast.SelectorExpr:
			// t.Errorf and friends: assertive by name on any receiver, because a test that calls
			// Fatalf on anything is not the degenerate case this looks for.
			if assertive[fn.Sel.Name] {
				found = true
			}
			// t.Run(...) can fail the test through its subtest -- but ONLY when the receiver is the
			// test's own *testing.T. "Run" is an ordinary method name: pipe.Run, srv.Run, cmd.Run.
			// Accepting any .Run cleared TestProductionScenario_HighVolumeDedup, which calls
			// pipe.Run on a consolidation pipeline and thereafter only t.Log -- an assertion-free
			// test the audit reported as clean, and the reason the "inert backlog is ZERO" figure
			// was true against this detector's count rather than against the real population.
			if fn.Sel.Name == "Run" && testingReceiver[identName(fn.X)] {
				found = true
			}
			// A helper reached through a receiver (h.assertThing) can assert too.
			if hasAssertPrefix(fn.Sel.Name) {
				found = true
			}
			// An assertion LIBRARY call: assert.Contains(t, ...), require.NoError(t, ...). The
			// PACKAGE qualifier carries the meaning, not the method name -- checking only the method
			// missed every testify call and reported five fully-asserting config-watcher tests as
			// inert on this detector's first run.
			if pkg, ok := fn.X.(*ast.Ident); ok && hasAssertPrefix(pkg.Name) {
				found = true
			}
		case *ast.Ident:
			// A package-local helper: assume it may assert rather than reporting a false positive.
			if localFuncs[fn.Name] {
				found = true
			}
		}
		return true
	})
	return found
}

// slopGoFiles returns the Go files under the scan roots. tests=true selects _test.go files only;
// tests=false selects non-test files only.
func slopGoFiles(t *testing.T, tests bool) []string {
	t.Helper()
	root := repoRootForSlop(t)
	var out []string
	for _, sub := range slopScanRoots {
		_ = filepath.Walk(filepath.Join(root, sub), func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			if !strings.HasSuffix(path, ".go") {
				return nil
			}
			// Never scan a worktree copy: a review worktree holds a second full checkout, and every
			// finding in it would be a duplicate of one already reported from the real tree.
			if strings.Contains(path, "/.claude/worktrees/") || strings.Contains(path, "/vendor/") {
				return nil
			}
			if strings.HasSuffix(path, "_test.go") == tests {
				out = append(out, path)
			}
			return nil
		})
	}
	if len(out) == 0 {
		t.Fatal("no Go files found under the scan roots; the audit would pass vacuously")
	}
	return out
}

func repoRootForSlop(t *testing.T) string {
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

func relPath(t *testing.T, path string) string {
	t.Helper()
	rel, err := filepath.Rel(repoRootForSlop(t), path)
	if err != nil {
		return path
	}
	return rel
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// repoRootArtifactExts are file kinds that have no business at the root of a Go module. Each is a
// one-off session's leftovers rather than a build input: screenshots proving a manual check, an npm
// lockfile from a Playwright session, a packaged handoff.
var repoRootArtifactExts = map[string]string{
	".png":  "a screenshot",
	".jpg":  "a screenshot",
	".jpeg": "a screenshot",
	".gif":  "a screenshot",
	".zip":  "an archive",
	".tar":  "an archive",
	".tgz":  "an archive",
}

// TestSlopAudit_NoOrphanedArtifactsAtTheRepoRoot keeps one-off session leftovers out of the root.
//
// It found 11 screenshots (2.1 MB, zero references from any tracked file), a package-lock.json with
// no package.json anywhere in the tree — inert, and actively misleading, since `npm ci` fails on it
// and a reader infers a Node toolchain that does not exist — and half of a two-part UI handoff
// packet whose other half was never committed (#371).
//
// The root is scanned rather than the whole tree because these files are not wrong everywhere: a
// screenshot that documents a surface belongs in docs/ next to the page it illustrates, and a test
// fixture belongs in testdata/. It is the root that has no legitimate use for them.
func TestSlopAudit_NoOrphanedArtifactsAtTheRepoRoot(t *testing.T) {
	t.Parallel()

	root := repoRootForSlop(t)
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read repo root: %v", err)
	}
	var found []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if kind, bad := repoRootArtifactExts[strings.ToLower(filepath.Ext(name))]; bad {
			// Only TRACKED files: an untracked scratch file in someone's working directory is
			// their business, and failing on it would make the suite depend on local mess.
			if isTrackedByGit(t, root, name) {
				found = append(found, name+"  ("+kind+")")
			}
		}
	}
	if name := "package-lock.json"; isTrackedByGit(t, root, name) && !fileExists(filepath.Join(root, "package.json")) {
		found = append(found, name+"  (an npm lockfile with no package.json: `npm ci` fails on it and it implies a toolchain that does not exist)")
	}
	sort.Strings(found)

	if len(found) > 0 {
		t.Errorf("orphaned artifacts committed at the repository root:\n  %s\n\n"+
			"These are one-off session leftovers. A screenshot documenting a surface belongs in docs/\n"+
			"beside the page it illustrates; a fixture belongs in testdata/; a screenshot proving a\n"+
			"one-time check belongs nowhere.", strings.Join(found, "\n  "))
	}
}

func isTrackedByGit(t *testing.T, root, name string) bool {
	t.Helper()
	cmd := exec.Command("git", "ls-files", "--error-unmatch", name)
	cmd.Dir = root
	return cmd.Run() == nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// docsMarkerRE matches an unfinished-work marker in MARKDOWN, in the forms that actually mean one:
// a status cell in a table, a line that opens with the marker, an unchecked task item, or an HTML
// comment. Prose ABOUT markers ("closed the no-TODOs rule to zero") is not a marker, and matching it
// would make the gate unusable in exactly the documents that discuss this problem.
var docsMarkerRE = regexp.MustCompile(
	`(\| *(TODO|FIXME|HACK|STUB) *\|)` +
		`|(^ *(TODO|FIXME|HACK|STUB):)` +
		`|(^ *- \[ \] *(TODO|FIXME))` +
		`|(<!-- *(TODO|FIXME))`)

// TestSlopAudit_NoUnfinishedMarkersInDocs extends class 3 to the documentation tree.
//
// slopScanRoots covers internal/, cmd/ and scripts/ — and docs/ was outside it, which is how 40
// `TODO` rows accumulated in ONE file: docs/releases/v1.0.0-footprint.md's gap register, still
// marked TODO three months after the release it belonged to shipped, with four of four spot-checks
// turning out to be work that had long since landed (#375).
//
// That is worse than an untidy file. It is a false-negative surface: a reader looking for open work
// sees 40 items and cannot tell which are real, so the document answers no question and is worse
// than absent. It is also an ungated deferral — the project rule is never to defer silently, and a
// row with no owner, no date and no issue is exactly that.
//
// docs/plans/ is excluded because it is gitignored working material, not published documentation.
func TestSlopAudit_NoUnfinishedMarkersInDocs(t *testing.T) {
	t.Parallel()

	root := repoRootForSlop(t)
	var found []string
	err := filepath.Walk(filepath.Join(root, "docs"), func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		if strings.Contains(filepath.ToSlash(path), "/docs/plans/") {
			return nil
		}
		src, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		for i, line := range strings.Split(string(src), "\n") {
			if docsMarkerRE.MatchString(line) {
				found = append(found, relPath(t, path)+":"+itoa(i+1)+"  "+strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk docs: %v", err)
	}
	sort.Strings(found)
	if len(found) > 0 {
		t.Errorf("unfinished-work markers in published documentation:\n  %s\n\n"+
			"A marker with no owner, no date and no issue reads as tracked work and is not. Close it,\n"+
			"file it as an issue, or -- if the document is a historical record of a release that has\n"+
			"already shipped -- say so in the document and give the column a status that means what\n"+
			"it says.", strings.Join(found, "\n  "))
	}
}

// rustPathRE matches a reference to a file in the deleted Rust codebase.
var rustPathRE = regexp.MustCompile(`(?:crates/)?[a-zA-Z0-9_./-]+\.rs(?::\d+)?`)

// TestSlopAudit_NoReferencesToTheDeletedRustCodebase keeps dangling file pointers out.
//
// v0.11.4 was the final Rust release and v1.0.0 "replaces the Rust implementation entirely"
// (docs/releases/v1.0.0-footprint.md, 2026-04-11). Six minor releases later, 81 lines of Go comment
// still explained this codebase by pointing at specific .rs files — `crates/roboticus-pipeline/src/
// core/tool_prune.rs`, `revenue_scoring.rs`, `context_builder.rs:356-369` — none of which exist in
// any tree the reader can open (#367).
//
// This gate is deliberately narrow. It bans the dangling POINTER, not the prose: a comment saying a
// threshold or an ordering was chosen to match the Rust implementation still explains WHY the code
// is the way it is, and deleting that would trade a broken link for a lost reason. What cannot stay
// is an instruction to go read a file that is not there.
//
// The `.rs` extension appearing as DATA -- language detection, a file-type table -- is not a
// reference, so only comment lines are scanned.
func TestSlopAudit_NoReferencesToTheDeletedRustCodebase(t *testing.T) {
	t.Parallel()

	var found []string
	for _, path := range append(slopGoFiles(t, false), slopGoFiles(t, true)...) {
		src, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for i, line := range strings.Split(string(src), "\n") {
			trimmed := strings.TrimSpace(line)
			if !strings.HasPrefix(trimmed, "//") && !strings.HasPrefix(trimmed, "*") {
				continue
			}
			if m := rustPathRE.FindString(line); m != "" {
				found = append(found, relPath(t, path)+":"+itoa(i+1)+"  "+m)
			}
		}
	}
	sort.Strings(found)
	if len(found) > 0 {
		t.Errorf("comments pointing at files in the deleted Rust codebase:\n  %s\n\n"+
			"That code was removed at v1.0.0 and no reader can open these paths. Say what the code\n"+
			"DOES, or why it was built that way -- a reason survives the codebase it came from, a\n"+
			"file path does not.", strings.Join(found, "\n  "))
	}
}

// sharedBodyMarker separates each instruction file's own header from the body they share.
const sharedBodyMarker = "<!-- SHARED-BODY: identical in AGENTS.md and CLAUDE.md; gated by TestAgentInstructionFiles_ShareOneBody -->"

// TestAgentInstructionFiles_ShareOneBody keeps AGENTS.md and CLAUDE.md from drifting apart.
//
// They were 189 identical lines out of ~250, both opening by declaring themselves a POINTER to
// docs/contributing.md and then restating ~240 lines of rules that, by their own first paragraph,
// live canonically somewhere else. And they had already drifted: AGENTS.md carried a Mission
// Statement CLAUDE.md did not, and CLAUDE.md carried a second `# CLAUDE.md` H1 nested under the
// first, a paste artifact (#372).
//
// This matters more than ordinary doc duplication because these files are INSTRUCTIONS TO AGENTS.
// Two agents reading two files that are supposed to be the same, and are not, get different
// instructions -- and the divergence is invisible to both of them.
//
// A symlink would remove the duplication structurally, and is rejected on purpose: this project is
// developed on a Windows host as well, where git symlinks require core.symlinks and fail quietly
// when it is unset. A gate that holds two real files identical works everywhere the repo does.
func TestAgentInstructionFiles_ShareOneBody(t *testing.T) {
	t.Parallel()

	root := repoRootForSlop(t)
	bodies := map[string]string{}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		src, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		idx := strings.Index(string(src), sharedBodyMarker)
		if idx < 0 {
			t.Fatalf("%s no longer carries the shared-body marker. The two files must share one body; "+
				"if that changed deliberately, remove this gate in the same diff.", name)
		}
		bodies[name] = string(src)[idx:]
	}
	if bodies["AGENTS.md"] != bodies["CLAUDE.md"] {
		t.Error("AGENTS.md and CLAUDE.md have drifted below the shared-body marker.\n\n" +
			"These are instructions to agents. Two agents reading two versions of the same rules get\n" +
			"different instructions, and neither can see the divergence. Edit one, copy to the other,\n" +
			"or move the rule to docs/contributing.md, which both already name as canonical.")
	}
}

// trackedFiles returns every git-tracked file as an absolute path. Tracked only: an untracked
// scratch file in someone's working directory must not move a ratchet.
func trackedFiles(t *testing.T) []string {
	t.Helper()
	root := repoRootForSlop(t)
	cmd := exec.Command("git", "ls-files")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	var paths []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			paths = append(paths, filepath.Join(root, line))
		}
	}
	return paths
}

// legacyBundledLocalDeclarationFile is the ONE production file allowed to name the retired
// "bundled-local" placeholder: the one-way config heal that rewrites it out of installs created
// before the rename. It has to say the string in order to recognise it.
const legacyBundledLocalDeclarationFile = "internal/core/config_repair.go"

// TestSlopAudit_TheRetiredBundledLocalPlaceholderStaysRetired keeps a removed placeholder removed.
//
// "bundled-local" named no real GGUF. It stood in for whatever the bundled chat host happened to
// be serving, so status and routing could not report what actually answered a turn, and the
// operator saw a placeholder where the model's name belonged. It was eliminated from routing,
// config, and the dashboard, and the elimination has been re-done more than once: it survived in a
// soak runner and in dashboard copy after the first sweep, and the soak straggler failed a release
// gate months later.
//
// A string that has to be deleted twice will be reintroduced a third time, which is what this
// stops. The exemption is exactly one file, the config heal that rewrites the value out of older
// installs, and it is named here rather than pattern-matched so adding a second exemption is a
// deliberate edit to this test rather than a quiet widening.
//
// Test files are exempt as a class: several assert the placeholder is ABSENT from output, and they
// cannot do that without naming it.
func TestSlopAudit_TheRetiredBundledLocalPlaceholderStaysRetired(t *testing.T) {
	t.Parallel()

	var found []string
	for _, path := range slopGoFiles(t, false) {
		rel := relPath(t, path)
		if rel == legacyBundledLocalDeclarationFile {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for i, line := range strings.Split(string(src), "\n") {
			if strings.Contains(line, "bundled-local") {
				found = append(found, rel+":"+itoa(i+1))
			}
		}
	}
	sort.Strings(found)
	if len(found) > 0 {
		t.Errorf("the retired \"bundled-local\" placeholder is back in production code:\n  %s\n\n"+
			"It names no real GGUF, so anything reporting it tells the operator a placeholder where\n"+
			"the model's name belongs. Use the real pinned model. The only file allowed to say it is\n"+
			"%s, the one-way heal that rewrites it out of older installs.",
			strings.Join(found, "\n  "), legacyBundledLocalDeclarationFile)
	}
}

// privateWorkflowTermDigests is the ban list for the operator's private workflow, held as SHA-256
// digests of lowercased tokens rather than as the tokens themselves.
//
// The digests are the whole point. A gate that forbids a string normally has to SPELL that string,
// which would put every term back into the public repository this test exists to keep them out of --
// the check would become the leak. Hashing lets the gate be specific and public at the same time.
//
// It is a ban list rather than a ratchet because the correct count is zero and always was. The terms
// entered the repo as narrative colour in comments, fixtures and architecture data, describing what a
// live gate run had been pointed at; none of them was ever load-bearing for the code.
//
// WHY THIS EXISTS AT ALL: the terms were removed once, in a commit whose stated purpose was that the
// repository is public. That pass edited three lines that still carried the institution's name and
// never opened six files carrying the credential key names. A removal that has to happen twice will
// happen a third time, which is exactly what this stops.
//
// To ban a further term, add the SHA-256 of its lowercased form. Do not write the term in this file.
var privateWorkflowTermDigests = map[string]struct{}{
	"c356cef035ba1a2f9bad7db453ea6d78edf0297d7ff6e01b6f8edf9788213e4a": {},
	"eafe15979d8c289f2ab453d34215dd62cb573d23b18da6e77860e8e6f3641451": {},
	"c907ece0292cc96ef3b019f7ee9bed136706b098c7a5b65e73f0ab3432b9076b": {},
	"0f22c91b3ac172efb981d73f3336077eb11f38fabd152f86cf02072878cc2dd3": {},
	"d769c3588479a05c526e00ab755c031770a51c25a0db2828400def5945f68c1f": {},
	"3de85ca2289bfa7be03c8b01df7c2fd1357c2a09ac9556fc52003334edb891c2": {},
	"c4918b6f7f5c57c1eb286afab4b6cce1af655d6e2f291b6238582ba8412ee678": {},
	"9423b8a088448df29c1d4c748842f119be698c94c33c1aa1dba0b01fbfba97ba": {},
	"3b51715fb0c1b3b9293c79770e507cf461d7850ac3300c650ac0ad1177509b45": {},
	"ce2fe7f083497973a2ab5fee6649271f9c04ae54e13b14b1071f62c879caae9b": {},
	"cdb560121ebcd8e70d2e84e284531c52f463bcc1987a84dacb1e3aa1089a05b3": {},
	"51f362abd94840346d18cc80f60429efe1705dec27b10060e4e60ee1ca7087e9": {},
	"e918fdbd8458ceaebf4f8c6f4c451e3a48da30da8d6cdf982c5774f358023630": {},
	"92d46204d8e9aeb3b37873c794348b3132ab9c9f33a89f2063c46180914c0104": {},
	"9df5c54933340b7f41abfd8c878e52b983ddbae7c1ecf793035b157ac4bed5ed": {},
	"ec8b778e04b2ff16f644d1d58b86e2f25ce380bcbe1c6eb83e6bffb89a941fba": {},
	"45c849714eed79ed50fe3922aa4fe97b6debc59c784ffa1416b198d5d22275ea": {},
	"0a4116743cb20ae95d247e8de2d77aeaa31def198c101a5b54b379c3c2245044": {},
	"119a8d0ed4eab9b728c96bafad5a1281962f996010d35be9b4f9c6127a664187": {},
	"e83c0a7332a6ccfd6e4abd512380cf5d22a8906443dda87e8c53c977ef6c09cb": {},
	"c3f7cea30283e904e9f057847b3aa86f72fe8a3df389bf2a0f62ffa5d62a2425": {},
	"2baf1021cc418266a522a48e0cab7bb1e680735e1c2cc7ddd69fdbb5e03b2708": {},
	"18b8a905f6f945c9992bb64e538f2a35f575ccc2b5b97315b166fa19b973ee69": {},
}

// privateTermWordRE extracts comparable tokens. Dots and hyphens are kept inside a token so a domain
// and a hyphenated compound survive as one word; a leading letter or digit is required so punctuation
// runs do not become tokens.
var privateTermWordRE = regexp.MustCompile(`[\p{L}\p{N}][\p{L}\p{N}.'-]*`)

// privateTermDigest hashes one already-lowercased candidate.
func privateTermDigest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// TestSlopAudit_NoPrivateWorkflowTerms keeps the operator's private workflow out of a public repo.
//
// Both single words and adjacent PAIRS are checked, because several of the terms are two words and a
// unigram-only check would miss every one of them -- the same blind spot that let a word-boundary
// regex report this class clean while three instances sat in the tree.
//
// Binary files are skipped by a UTF-8 validity test rather than by extension: a compressed image can
// contain any byte sequence, and one in this repo happens to contain a short banned token by pure
// coincidence. Deciding by content rather than by filename keeps that from being either a false
// failure or a hand-maintained exemption list.
//
// The failure names the FILE AND LINE and never the term, for the same reason the list is hashed.
// Open the line; the offending word is in it.
func TestSlopAudit_NoPrivateWorkflowTerms(t *testing.T) {
	t.Parallel()

	self := filepath.Base("slop_audit_test.go")
	var found []string
	for _, path := range trackedFiles(t) {
		if filepath.Base(path) == self {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil || !utf8.Valid(src) {
			continue
		}
		for i, line := range strings.Split(string(src), "\n") {
			words := privateTermWordRE.FindAllString(strings.ToLower(line), -1)
			hit := false
			for j, w := range words {
				if _, bad := privateWorkflowTermDigests[privateTermDigest(w)]; bad {
					hit = true
					break
				}
				if j+1 < len(words) {
					if _, bad := privateWorkflowTermDigests[privateTermDigest(w+" "+words[j+1])]; bad {
						hit = true
						break
					}
				}
			}
			if hit {
				found = append(found, relPath(t, path)+":"+itoa(i+1))
			}
		}
	}
	sort.Strings(found)
	if len(found) > 0 {
		t.Errorf("a term from the private-workflow ban list is committed at:\n  %s\n\n"+
			"This repository is PUBLIC. These terms describe the operator's private workflow and its\n"+
			"subject, and they are never load-bearing for the code -- say what the code DOES instead.\n"+
			"The term is not printed here on purpose; open the line and it is the identifying word.",
			strings.Join(found, "\n  "))
	}
}
