package main

// domain_fact_ratchet_test.go - one fact, one owner, enforced.
//
// WHY THIS EXISTS. `systemic-problems-first` is a CRITICAL, protected rule in
// docs/architext/data/rules.json, and its recorded rationale names the failure exactly:
// "divergent execution paths, duplicated policy, or local patches that leave the same defect
// elsewhere." The v1.7.0 cycle violated it six times:
//
//	directories a walk must skip      4 copies  -> a file count cost 20s, 25x slower than needed
//	write-destination argument names  3 copies  -> .env and wallet.json guard bypassed, unaudited
//	how long a record class is kept   2 copies  -> a 30-day literal overrode a 365-day setting
//	what duration_ms means            2 copies  -> waited-on time billed to the framework
//	whether loopback is trusted       2 copies  -> two trust models in one binary
//	which retention class a table is  2 copies  -> the only record of a payment deleted at 30 days
//
// Four shipped as defects. Two destroyed data. Every one passed CI, unit tests and lint, and four
// passed an ABORT premortem, because each copy is individually CORRECT. Nothing that examines code
// in isolation can see the defect: it lives in the relationship between files.
//
// So the rule was stated where humans and agents read it, and enforced nowhere. This is the
// enforcement. A fact gets an owner; anything else naming it fails the build.
//
// A baseline is NOT an exemption. It is the count that may fall and may not rise, so an open
// duplication cannot quietly become a wider one while its issue waits. Lowering a number here
// without doing the work is a lie in the same commit that claims progress.

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// domainFact is a fact that must live in exactly one place, and the literals that betray a
// private restatement of it.
type domainFact struct {
	name string
	// owner is the repo-relative file allowed to state the fact. Empty means the fact has no
	// owner yet: the aggregation is still to be built, and the baseline holds the line meanwhile.
	owner string
	// tells are literals that appear in any private restatement. Chosen to be the member a copy
	// cannot omit, so a partial list still trips the check.
	tells []string
	// baseline is every shipped file that states the fact today besides the owner. It may shrink
	// and may never grow.
	baseline []string
	// issue tracks the work to remove the baseline. Required whenever baseline is non-empty:
	// an unexplained exemption is how a ratchet becomes decoration.
	issue string
}

var domainFacts = []domainFact{
	{
		name:  "directories a recursive walk must skip",
		owner: "internal/agent/tools/walk_prune.go",
		tells: []string{`"node_modules"`},
		// Closed: four walkers collapsed into two tiers in e34d4e1b, measured 25x.
		baseline: nil,
	},
	{
		name: "argument names that carry a write destination",
		// No owner yet. write_file and edit_file accept path, file_path, file and target_path;
		// the policy guard's copy is missing two of them, so a write addressed by the alias the
		// tool itself advertises skips the credential-file check and writes no audit row. The
		// defect there is omission, which a restatement check cannot see -- this holds the count
		// at three so a FOURTH copy cannot appear while the aggregation is built.
		tells: []string{`"target_path"`},
		baseline: []string{
			"internal/agent/tools/builtins.go",
			"internal/agent/tools/semantics.go",
			"internal/agent/tools/tool_normalize.go",
		},
		issue: "KOP-203 (#451)",
	},
	{
		name:  "what to instruct when a filesystem inspection target is ambiguous",
		owner: "internal/pipeline/inspection_shaping.go",
		// Five call sites wrote this hint with their own wording and did not agree on the POLICY:
		// two branches told the model to ask the user before inspecting anything, while the others
		// told it to inspect first and never claim inability without a failed tool call. Both
		// shipped, and whichever was assembled won the turn. ADV-SCHEDULER-IDENTIFIER-CROSS-TOPIC
		// failed when the asking branch won: the agent asked where the vault was without looking,
		// exactly as instructed, and the gate failed it for citing no tool.
		//
		// "claim inability" is the tell because it is the load-bearing clause of the policy: any
		// restatement either carries it (and belongs with the owner) or omits it (and is the
		// contradiction returning).
		tells:    []string{"claim inability"},
		baseline: nil,
	},
}

// TestDomainFacts_HaveExactlyOneOwner fails when shipped code restates a fact outside its owner.
func TestDomainFacts_HaveExactlyOneOwner(t *testing.T) {
	files, err := shippedGoFiles()
	if err != nil {
		t.Fatalf("collect shipped files: %v", err)
	}

	for _, fact := range domainFacts {
		if len(fact.baseline) > 0 && fact.issue == "" {
			t.Errorf("domain fact %q carries a baseline with no tracking issue; an unexplained "+
				"exemption is how a ratchet becomes decoration", fact.name)
		}
		allowed := map[string]bool{}
		if fact.owner != "" {
			allowed[fact.owner] = true
		}
		for _, b := range fact.baseline {
			allowed[b] = true
		}

		var found []string
		for _, f := range files {
			body, readErr := os.ReadFile(f.abs)
			if readErr != nil {
				continue
			}
			text := string(body)
			for _, tell := range fact.tells {
				if strings.Contains(text, tell) {
					found = append(found, f.rel)
					break
				}
			}
		}
		sort.Strings(found)

		var offenders, stale []string
		for _, f := range found {
			if !allowed[f] {
				offenders = append(offenders, f)
			}
		}
		for f := range allowed {
			if f == fact.owner {
				continue
			}
			if !containsString(found, f) {
				stale = append(stale, f)
			}
		}
		sort.Strings(stale)

		if len(offenders) > 0 {
			owner := fact.owner
			if owner == "" {
				owner = "(no owner yet - build the aggregation, see " + fact.issue + ")"
			}
			t.Errorf("%q is stated in files that do not own it:\n  %s\nOwner: %s\n"+
				"This is the rule `systemic-problems-first`: a second copy is not a second bug, "+
				"it is the same bug twice, and the copies drift because each one is individually "+
				"correct. Move the fact to its owner, or extend the owner and call it.",
				fact.name, strings.Join(offenders, "\n  "), owner)
		}
		if len(stale) > 0 {
			t.Errorf("%q lists baseline files that no longer state it:\n  %s\n"+
				"Good news: remove them from the baseline so the ratchet holds the new, lower line.",
				fact.name, strings.Join(stale, "\n  "))
		}
	}
}

type shippedFile struct{ abs, rel string }

// shippedGoFiles returns non-test Go files under internal/ and cmd/: the code that actually runs
// in an operator's install. Tests legitimately name these literals to assert ABOUT them, and
// scripts/ holds repo-scanning build tooling that walks this checkout rather than a user's tree.
func shippedGoFiles() ([]shippedFile, error) {
	var out []shippedFile
	for _, root := range []string{"internal", "cmd"} {
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			out = append(out, shippedFile{abs: path, rel: filepath.ToSlash(path)})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}
