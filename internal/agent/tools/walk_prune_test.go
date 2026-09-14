// Code organization: part of package tools, split by responsibility (~500-line cap).

package tools

import "testing"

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

// Duplication enforcement for this fact lives in the repo-root domain-fact ratchet
// (TestDomainFacts_HaveExactlyOneOwner), not here: a second ratchet for one fact would be the
// same defect it exists to prevent. These tests cover the tier BEHAVIOR.
