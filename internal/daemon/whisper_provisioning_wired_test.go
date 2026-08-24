package daemon

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// TestWhisperProvisioningHasALiveCaller is the anti-KOP-56 (#289) check: a provisioner that
// only tests call is not provisioning anything in production. It asserts, over the
// package's NON-test sources, that (1) the whisper sidecar actually calls the pinned
// artifact fetcher and (2) something outside the sidecar's own file starts it. Either
// link missing means the artifacts are never fetched on a real daemon, which no
// unit test of the fetcher itself would notice.
func TestWhisperProvisioningHasALiveCaller(t *testing.T) {
	calls := nonTestCallsByFile(t)

	if !calledIn(calls, "whisper_sidecar.go", "llm.ProvisionGGUF") {
		t.Error("whisper_sidecar.go never calls llm.ProvisionGGUF: the pinned model is never fetched on a live daemon")
	}
	starters := filesCalling(calls, "startWhisperSidecar", "whisper_sidecar.go", "whisper_attest.go")
	if len(starters) == 0 {
		t.Error("no non-test file outside whisper_sidecar.go calls startWhisperSidecar: the provisioning path is dead code on a live daemon")
	}
	for _, f := range starters {
		t.Logf("startWhisperSidecar is started from %s", f)
	}
}

// nonTestCallsByFile maps each non-test file in this package to the call names it
// makes ("llm.ProvisionGGUF" for a package-qualified call, "startWhisperSidecar" for a
// plain one).
func nonTestCallsByFile(t *testing.T) map[string][]string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read daemon package dir: %v", err)
	}
	fset := token.NewFileSet()
	out := map[string][]string{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				out[name] = append(out[name], fn.Name)
			case *ast.SelectorExpr:
				// Both forms are recorded: the qualified one identifies a package call
				// (llm.ProvisionGGUF), the bare one matches a method call on a receiver
				// whose name is an implementation detail (d.startWhisperSidecar).
				if x, ok := fn.X.(*ast.Ident); ok {
					out[name] = append(out[name], x.Name+"."+fn.Sel.Name)
				}
				out[name] = append(out[name], fn.Sel.Name)
			}
			return true
		})
	}
	if len(out) == 0 {
		t.Fatal("parsed no non-test files; the wiring check would pass vacuously")
	}
	return out
}

func calledIn(calls map[string][]string, file, name string) bool {
	for _, c := range calls[file] {
		if c == name {
			return true
		}
	}
	return false
}

// filesCalling lists the files calling name, ignoring the sidecar's own files so a
// self-recursive reference cannot satisfy the check.
func filesCalling(calls map[string][]string, name string, ignore ...string) []string {
	var out []string
	for file, names := range calls {
		if contains(ignore, file) {
			continue
		}
		if contains(names, name) {
			out = append(out, file)
		}
	}
	return out
}

func contains(haystack []string, needle string) bool {
	for _, h := range haystack {
		if h == needle {
			return true
		}
	}
	return false
}
