package admin

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// advisedMechanicSubcommand finds every place the codebase tells an operator to RUN a mechanic
// subcommand, e.g. "run `roboticus mechanic repair` to heal" or "apply via `roboticus mechanic
// repair`".
//
// Deliberately keyed on an imperative lead-in rather than matching the bare command anywhere. Prose
// that records history - "it was formerly `roboticus mechanic defrag --mode=code`" - is accurate and
// must not be flagged; a guard that fails on true statements gets suppressed rather than obeyed.
var advisedMechanicSubcommand = regexp.MustCompile(
	"(?:run|running|via|apply via|applies via|use) `roboticus mechanic ([a-z][a-z-]*)`")

// Operator-facing advice must name a command that actually exists.
//
// WHY THIS MATTERS: the per-domain mechanic subcommands (config-repair, autonomic, workspace,
// plugins-skills, security) were folded into `check` and `repair`, but the daemon heartbeat kept
// telling operators to run `roboticus mechanic config-repair`. That command was gone. Invoking the
// advised string fell through to plain diagnostics and reported everything healthy, so the operator's
// reasonable conclusion was that the finding had resolved itself — while the invalid config value the
// heartbeat had detected went on capping every autonomous turn at a tenth of its intended budget.
//
// A remediation string that names a nonexistent command is worse than no message at all: it converts
// a real finding into a dead end and spends the operator's trust doing it. This is cheap to check and
// the refactor that caused it will happen again.
func TestAdvisedMechanicCommandsExist(t *testing.T) {
	registered := map[string]bool{}
	for _, c := range mechanicCmd.Commands() {
		registered[c.Name()] = true
		for _, alias := range c.Aliases {
			registered[alias] = true
		}
	}
	if len(registered) == 0 {
		t.Fatal("no mechanic subcommands registered; the guard cannot verify anything")
	}

	root := repoRootForAdviceScan(t)
	found := map[string][]string{} // subcommand -> files advising it
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			if info != nil && info.IsDir() && shouldSkipAdviceDir(info.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		for _, m := range advisedMechanicSubcommand.FindAllStringSubmatch(string(data), -1) {
			rel, _ := filepath.Rel(root, path)
			found[m[1]] = append(found[m[1]], rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking the tree: %v", err)
	}
	if len(found) == 0 {
		t.Skip("no mechanic advice strings found to verify")
	}
	for sub, files := range found {
		if !registered[sub] {
			t.Errorf("advice names `roboticus mechanic %s`, which is not a registered subcommand (advised in: %s); "+
				"registered are %v", sub, strings.Join(files, ", "), keysOf(registered))
		}
	}
}

func repoRootForAdviceScan(t *testing.T) string {
	t.Helper()
	// cmd/admin -> repo root
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolving repo root: %v", err)
	}
	return root
}

func shouldSkipAdviceDir(name string) bool {
	switch name {
	case ".git", ".claude", ".cursor", "node_modules", "vendor", "testdata", "tmp-soak-suite":
		return true
	}
	return false
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// Guard the guard: cobra must still expose the two subcommands the advice relies on, so a rename
// that drops one fails here rather than silently making every advice string stale again.
func TestMechanicExposesCheckAndRepair(t *testing.T) {
	want := map[string]bool{"check": false, "repair": false}
	for _, c := range mechanicCmd.Commands() {
		if _, ok := want[c.Name()]; ok {
			want[c.Name()] = true
		}
	}
	for name, present := range want {
		if !present {
			t.Errorf("mechanic no longer exposes %q; every remediation string naming it is now stale", name)
		}
	}
	var _ *cobra.Command = mechanicCmd
}
