package cmd

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// No test may redirect the home directory by setting HOME or USERPROFILE itself.
//
// HOME and USERPROFILE are per-platform ANALOGS of one concept, and core.homeDir is the only place
// that maps the concept onto this platform's variable. A test that sets HOME by hand therefore
// isolates NOTHING on Windows -- homeDir reads USERPROFILE there and returns the developer's real
// home -- while passing green on macOS/Linux and on a fresh Windows CI runner that has no state to
// destroy. The failure is invisible everywhere except a Windows box with real data on it.
//
// That is not a hypothetical: `go test ./internal/core/` on such a box overwrote an operator's live
// 21KB config with defaults on 2026-07-16, because five core test files isolated via
// testutil.SetHome(t, t.TempDir()). Config is the mildest case -- the same silent no-op points
// wallet.enc, the keystore, and state.db at real user data.
//
// The rule is centralization, not vigilance: redirect home in ONE place that owns the mapping.
//   - outside internal/core:  testutil.SetHome(t, dir)
//   - inside internal/core:   setHome(t, dir)   (testutil imports core, so it cannot import back)
//
// Both funnel into core.SetHomeDirOverride, which is platform-agnostic by construction.
func TestHomeIsolationIsCentralized(t *testing.T) {
	// The WHOLE repo, from the root: a guard that names its subtrees is a guard with holes. Listing
	// cmd/internal/testutil would let a root-level test (smoke_*_test.go, release_build_contract_test.go)
	// or any future top-level package hand-roll t.Setenv("HOME", ...) and silently evade the check --
	// which is the exact "enforced by prose, not mechanism" failure this test exists to end.
	roots := []string{".."}
	var offenders, clears []string

	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				switch d.Name() {
				// Not ours to police: dependencies, fixtures, and .claude/.swarm, which hold
				// full COPIES of this repo (worktrees) and would report every site twice.
				case "vendor", "node_modules", "testdata", ".git", ".claude", ".swarm", "docs":
					return filepath.SkipDir
				}
				return nil
			}
			// Only tests: production code legitimately reads these vars (core.homeDir owns the
			// mapping; script_exec builds a child env; the systemd unit resolves a sudo home).
			if !strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			fset := token.NewFileSet()
			f, perr := parser.ParseFile(fset, path, src, 0)
			if perr != nil {
				return nil // unparseable file is not this test's concern
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 {
					return true
				}
				lit, ok := call.Args[0].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				site := fmt.Sprintf("%s:%d", path, fset.Position(lit.Pos()).Line)
				switch calledName(call) {
				case "Setenv":
					switch strings.Trim(lit.Value, `"`) {
					case "HOME", "USERPROFILE":
						offenders = append(offenders, site)
					}
				case "SetHomeDirOverride":
					// Clearing undoes any outer redirect (a package TestMain), so every later test
					// in the package resolves the real home. Restore the value the call returned.
					if strings.Trim(lit.Value, `"`) == "" {
						clears = append(clears, site)
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}

	if len(offenders) > 0 {
		t.Errorf("%d test site(s) redirect home by hand instead of through the centralized helper.\n"+
			"Setting HOME is a SILENT NO-OP on Windows, so these tests write to the developer's REAL\n"+
			"home (~/.roboticus: config, wallet, keystore, state.db) while looking isolated.\n"+
			"Use testutil.SetHome(t, dir), or setHome(t, dir) inside internal/core.\nSites:\n  %s",
			len(offenders), strings.Join(offenders, "\n  "))
	}
	if len(clears) > 0 {
		t.Errorf("%d test site(s) clear the home override with SetHomeDirOverride(\"\").\n"+
			"That undoes an outer redirect, so later tests in the package use the REAL home.\n"+
			"Restore the previous value: previous := SetHomeDirOverride(dir); defer/Cleanup SetHomeDirOverride(previous).\nSites:\n  %s",
			len(clears), strings.Join(clears, "\n  "))
	}
}

// calledName is the function name of a call, with or without a package qualifier.
func calledName(call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		return fn.Sel.Name
	case *ast.Ident:
		return fn.Name
	}
	return ""
}
