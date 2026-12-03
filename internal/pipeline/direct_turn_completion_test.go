package pipeline

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// THE MISS THIS PREVENTS. The completion epilogue -- store the trace, store the diagnostics,
// complete the task, guard the outcome -- was copy-pasted across twelve sites in nine files. Any
// change to how a direct turn is finalized had to be applied twelve times, and the one you skipped
// still compiled, still returned an Outcome, and still passed its own test (KOP-132 (#366)).
//
// So the gate is not "is the helper nice", it is that no direct stage may grow its own copy back.
func TestDirectStages_DoNotReimplementTheCompletionEpilogue(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	var offenders []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if name == "direct_turn_completion.go" {
			continue // the one legitimate implementation
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(src)
		// The signature of a hand-rolled copy: the turn-trace write and tasks.Complete in the same
		// file, with an inline Outcome carrying a runtime model label. Sites that legitimately
		// differ (an existing Outcome, a delegation path that records an event first) do not match.
		if strings.Contains(text, "p.storeTurnTrace(ctx, pc,") &&
			strings.Contains(text, "p.inflight.Tasks.Complete(pc.taskID)") &&
			strings.Contains(text, "Model:     ModelRuntime") {
			offenders = append(offenders, name)
		}
	}
	if len(offenders) > 0 {
		t.Errorf("these files rebuild the direct-turn completion epilogue inline instead of calling "+
			"completeDirectTurn:\n  %s\n\nThe order of storeTrace / storeTurnDiagnostics / "+
			"tasks.Complete is load-bearing, and a copy that drifts from it still compiles and still "+
			"passes its own test.", strings.Join(offenders, "\n  "))
	}
}

// Every runtime model label must be a constant. The label identifies the turn in PERSISTED
// telemetry, so a typo silently splits one stage's history into two and neither half looks wrong.
func TestDirectStages_UseModelLabelConstantsNotLiterals(t *testing.T) {
	t.Parallel()

	var offenders []string
	err := filepath.Walk(".", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		if strings.HasSuffix(path, "_test.go") || filepath.Base(path) == "direct_turn_completion.go" {
			return nil
		}
		fset := token.NewFileSet()
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			if strings.HasPrefix(lit.Value, `"runtime/`) {
				offenders = append(offenders, path+":"+fset.Position(lit.Pos()).String())
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if len(offenders) > 0 {
		t.Errorf("runtime model labels written as string literals:\n  %s\n\nUse the ModelRuntime* "+
			"constants. These strings are identifiers in persisted telemetry, not display text.",
			strings.Join(offenders, "\n  "))
	}
}
