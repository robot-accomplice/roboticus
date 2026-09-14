package schedule

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestEveryHeartbeatTaskTypeIsConstructed fails a HeartbeatTask implementation that nothing ever
// creates.
//
// THE DEFECT THIS CLOSES: YieldLoopTask declared Kind() and Run(), satisfied the interface, and was
// never constructed anywhere -- not in the daemon, not in a test. It could not run under any
// configuration. What made it invisible is that its KIND was fully wired: TaskYield is declared,
// classified financial by the heartbeat's own switch, and asserted by two tests. The scaffolding
// around the absent implementation is what made the capability read as present, which is the
// recurring shape here rather than a one-off.
//
// R-BEH-34 already forbids this ("daemon subsystem loops must be wired into startup or removed") and
// named its enforcement as `go test ./cmd ./internal/daemon`. The violation lived in internal/schedule,
// outside both, so the mandate was documented and structurally unenforceable. This test is that
// enforcement, sited in the package that DECLARES the tasks, because that is the only place that
// necessarily sees all of them.
//
// Construction, not reachability, is the check on purpose. A type nothing constructs is dead by
// construction and that is decidable by reading the tree; full reachability needs a type-aware call
// graph, which is a separate tool's job and not something to approximate weakly here.
func TestEveryHeartbeatTaskTypeIsConstructed(t *testing.T) {
	t.Parallel()

	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("list package sources: %v", err)
	}

	// A HeartbeatTask implementation is a type with both Kind() and Run() methods.
	fset := token.NewFileSet()
	methods := map[string]map[string]bool{}
	for _, src := range sources {
		if strings.HasSuffix(src, "_test.go") {
			continue
		}
		f, perr := parser.ParseFile(fset, src, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", src, perr)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) == 0 {
				continue
			}
			recv := fn.Recv.List[0].Type
			if star, isStar := recv.(*ast.StarExpr); isStar {
				recv = star.X
			}
			id, isIdent := recv.(*ast.Ident)
			if !isIdent {
				continue
			}
			if methods[id.Name] == nil {
				methods[id.Name] = map[string]bool{}
			}
			methods[id.Name][fn.Name.Name] = true
		}
	}

	var taskTypes []string
	for name, m := range methods {
		if m["Kind"] && m["Run"] {
			taskTypes = append(taskTypes, name)
		}
	}
	if len(taskTypes) == 0 {
		t.Fatal("found no HeartbeatTask implementations at all; this test has stopped testing anything")
	}
	sort.Strings(taskTypes)

	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatalf("locate repo root: %v", err)
	}
	repo := strings.TrimSpace(string(root))

	var orphaned []string
	for _, name := range taskTypes {
		// Composite-literal construction, qualified or not, in any tracked PRODUCTION Go
		// file. Test files are excluded, and that exclusion is the whole check.
		//
		// As first written this counted construction in any tracked file, so a task
		// constructed by its own unit test satisfied it. MetricSnapshotTask (KOP-194 (#442)) passed
		// this gate for its entire life on the strength of tasks_test.go, while nothing in
		// the daemon ever created one. The gate proved the type was CONSTRUCTIBLE and
		// claimed it was WIRED, which is the wiring-blind shape the gate exists to catch,
		// in the gate itself. YieldLoopTask, the defect it was written against, had no
		// construction anywhere including tests, so the distinction never came up.
		out, _ := exec.Command("git", "-C", repo, "grep", "-lE",
			`(&|\[\]|= )(schedule\.)?`+name+`\{`, "--", "*.go").Output()
		var sites []string
		for _, f := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if f = strings.TrimSpace(f); f != "" && !strings.HasSuffix(f, "_test.go") {
				sites = append(sites, f)
			}
		}
		if len(sites) == 0 {
			orphaned = append(orphaned, name)
		}
	}

	if len(orphaned) > 0 {
		t.Errorf("heartbeat task types that nothing constructs:\n  %s\n\n"+
			"Each satisfies HeartbeatTask and can never run, because no code creates one. R-BEH-34\n"+
			"allows either outcome: wire it into startup, or remove it. Leaving it is the one option\n"+
			"that is not available, because a task type that exists and cannot run reads as a shipped\n"+
			"capability.", strings.Join(orphaned, "\n  "))
	}
}
