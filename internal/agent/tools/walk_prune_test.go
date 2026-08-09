// Code organization: part of package tools, split by responsibility (~500-line cap).

package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The two tiers exist because "skip this directory" has two different justifications, and
// collapsing them is how four walkers ended up with four disagreeing lists. These tests pin the
// distinction rather than the membership: a search tool must never silently miss a user's file,
// and a "what is in my project" walk must not spend twenty seconds inside build output.

func TestPruneTiers_SearchNeverSkipsAuthoredContent(t *testing.T) {
	// vendored source and build output can hold real files a user may want to FIND. A general
	// search that skipped them would answer wrongly, quietly, which is worse than answering slowly.
	for _, name := range []string{"vendor", "dist", "build", "target", "out", "coverage", ".next", "tmp"} {
		if PruneGeneratedDir(name) {
			t.Errorf("PruneGeneratedDir(%q) = true: a general-purpose search must not skip a "+
				"directory that can contain real files, or a glob silently misses a match", name)
		}
		if !PruneNonAuthoredDir(name) {
			t.Errorf("PruneNonAuthoredDir(%q) = false: a walk answering 'what is in my project' "+
				"must skip it", name)
		}
	}
}

func TestPruneTiers_GeneratedIsSkippedEverywhere(t *testing.T) {
	// Regenerable machine output holds nothing a human wrote, so no walker can lose a user's file
	// by skipping it, and every walker pays for descending into it.
	for _, name := range []string{".git", "node_modules", "__pycache__", ".venv",
		".mypy_cache", ".pytest_cache", ".ruff_cache", ".gradle"} {
		if !PruneGeneratedDir(name) {
			t.Errorf("PruneGeneratedDir(%q) = false", name)
		}
		if !PruneNonAuthoredDir(name) {
			t.Errorf("PruneNonAuthoredDir(%q) = false: the authored tier must be a SUPERSET of "+
				"the generated tier, or a project walk descends into caches a search already skips", name)
		}
	}
}

func TestPruneTiers_OrdinaryDirectoriesSurvive(t *testing.T) {
	for _, name := range []string{"internal", "docs", "src", "cmd", "scripts", "testdata"} {
		if PruneGeneratedDir(name) || PruneNonAuthoredDir(name) {
			t.Errorf("%q is pruned; a walk that skips ordinary source directories answers wrongly", name)
		}
	}
}

// TestNoWalkerKeepsItsOwnPruneList is a source ratchet, not a behavioral test.
//
// The defect this file fixes was not a wrong list, it was FOUR lists: glob_files, the
// filesystem-count and architecture-inspection direct stages, and the project inventory each had
// their own, and the one that got the performance fix was not the one costing twenty seconds a
// turn. Nothing about Go prevents a fifth walker from declaring a private list tomorrow, and
// nothing about a behavioral test would notice. So this greps for the tell.
func TestNoWalkerKeepsItsOwnPruneList(t *testing.T) {
	repoRoot := filepath.Join("..", "..", "..")
	// The one file allowed to name these directories, plus this test.
	allowed := map[string]bool{
		filepath.Join("internal", "agent", "tools", "walk_prune.go"):      true,
		filepath.Join("internal", "agent", "tools", "walk_prune_test.go"): true,
	}
	var offenders []string
	err := filepath.Walk(repoRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil || allowed[rel] {
			return nil
		}
		// Shipped code only. Tests legitimately name these directories to assert ABOUT them,
		// and scripts/ holds repo-scanning build tooling that walks this checkout rather than a
		// user's tree, so neither is what this ratchet is looking for.
		if strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		if !strings.HasPrefix(rel, "internal"+string(filepath.Separator)) &&
			!strings.HasPrefix(rel, "cmd"+string(filepath.Separator)) {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		// node_modules is the canonical member: any private prune list will contain it.
		if strings.Contains(string(data), `"node_modules"`) {
			offenders = append(offenders, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if len(offenders) > 0 {
		t.Errorf("these files name prune directories directly instead of calling "+
			"PruneGeneratedDir/PruneNonAuthoredDir:\n  %s\n"+
			"Four private lists is what made a file count cost 20s while the walker that got "+
			"the fix cost 0.9s. Use the shared set, or extend it and say which tier the name "+
			"belongs to and why.", strings.Join(offenders, "\n  "))
	}
}
