package main

// slop_ratchets_test.go - the pervasive, low-severity signatures that cannot be fixed in one diff.
//
// Each of these is a real convention this project holds and has drifted from at scale. None is
// severe enough to justify a one-shot sweep: converting 6,806 em-dashes across the tree would be a
// diff no reviewer could read, and splitting 13 oversized files at once would touch more code in one
// commit than the release it belongs to.
//
// So they ratchet. The number may fall and may not rise, which turns "we should tidy that up
// eventually" into a gate that fails the build when it gets worse. That is the same mechanism that
// took the inert-test backlog from 43 to zero, the mechanic coverage gaps from 19 to zero, and the
// dead exported symbols from 42 to zero - all of which also started as "too big to fix now".
//
// A ratchet is NOT an exemption, and lowering a number here without doing the work is a lie in the
// same commit that claims progress.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Em-dash budgets, per file kind. The em-dash is the most-cited single tell of machine-authored
// prose, and this project bans it in operator-facing writing outright.
//
// Operator-facing files are already at ZERO and stay there: README.md, CHANGELOG.md,
// docs/configuration.md and docs/wiki/** were converted in full (#376). What remains is comments and
// internal documentation, where the cost of a mass rewrite exceeds the benefit - verified: only 11
// occurrences sit inside Go string literals and NONE reaches a fmt.Print*, a .Msg( or a cobra help
// field, so no user-facing runtime output is affected.
const (
	maxEmDashesGo    = 3827
	maxEmDashesMd    = 1876
	maxEmDashesOther = 1103
)

// maxOversizedFiles is the count of non-test Go files over the ~500-line cap that architecture_rules
// §6.1 sets. Splitting them is real refactoring work with real regression risk, so the cap is held
// where it is rather than waived: no NEW file may cross it, and each release should take a few down.
const maxOversizedFiles = 13

const goFileLineCap = 500

// emDash is written as an ESCAPE, not as the character.
//
// The first version of this file spelled it literally, and the operator-facing conversion pass in
// the same commit rewrote it to a hyphen along with the prose - so the detector started counting
// hyphens, reported 597 in a README that contained zero em-dashes, and would have passed happily
// while the thing it guards drifted. A detector written in the character it detects is a detector
// that edits itself.
const emDash = "\u2014"

// operatorFacingGlobs are read by operators and must carry NO em-dashes at all.
var operatorFacingGlobs = []string{"README.md", "CHANGELOG.md", "docs/configuration.md", "docs/wiki/*.md"}

func TestSlopRatchet_OperatorFacingProseHasNoEmDashes(t *testing.T) {
	t.Parallel()

	root := repoRootForSlop(t)
	var offenders []string
	for _, pattern := range operatorFacingGlobs {
		matches, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			t.Fatalf("glob %s: %v", pattern, err)
		}
		for _, path := range matches {
			src, rerr := os.ReadFile(path)
			if rerr != nil {
				continue
			}
			if n := strings.Count(string(src), emDash); n > 0 {
				offenders = append(offenders, relPath(t, path)+"  ("+itoa(n)+")")
			}
		}
	}
	if len(offenders) > 0 {
		t.Errorf("em-dashes in operator-facing prose:\n  %s\n\n"+
			"These files are read by operators, and the project bans the em-dash there outright. Use\n"+
			"a hyphen with spaces, or restructure the sentence.", strings.Join(offenders, "\n  "))
	}
}

func TestSlopRatchet_EmDashCountDoesNotGrow(t *testing.T) {
	t.Parallel()

	counts := map[string]int{}
	for _, path := range trackedFiles(t) {
		src, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		n := strings.Count(string(src), emDash)
		if n == 0 {
			continue
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".go":
			counts["go"] += n
		case ".md":
			counts["md"] += n
		case ".json", ".py", ".sh", ".sql", ".yml", ".yaml", ".html":
			counts["other"] += n
		}
	}
	for kind, budget := range map[string]int{"go": maxEmDashesGo, "md": maxEmDashesMd, "other": maxEmDashesOther} {
		if counts[kind] > budget {
			t.Errorf("em-dashes in %s files: %d, ratchet allows %d.\n\n"+
				"The number may fall and may not rise. If this grew because new prose was written with\n"+
				"em-dashes, convert them rather than raising the budget - raising it is how a ratchet\n"+
				"becomes a comment.", kind, counts[kind], budget)
		}
	}
}

func TestSlopRatchet_OversizedFileCountDoesNotGrow(t *testing.T) {
	t.Parallel()

	var oversized []string
	for _, path := range trackedFiles(t) {
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			continue
		}
		rel := relPath(t, path)
		if !strings.HasPrefix(rel, "internal/") && !strings.HasPrefix(rel, "cmd/") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if n := len(strings.Split(string(src), "\n")); n > goFileLineCap {
			oversized = append(oversized, rel+"  ("+itoa(n)+" lines)")
		}
	}
	if len(oversized) > maxOversizedFiles {
		t.Errorf("non-test Go files over the %d-line cap: %d, ratchet allows %d:\n  %s\n\n"+
			"architecture_rules §6.1 caps a file at one dominant responsibility, and the line count is\n"+
			"the proxy. A NEW file over the cap is not allowed; the existing ones come down a few per\n"+
			"release.", goFileLineCap, len(oversized), maxOversizedFiles, strings.Join(oversized, "\n  "))
	}
}

// Lint-suppression budgets, per linter. A //nolint directive is a decision to accept a finding, and
// accepting one silently is how a green lint stops meaning anything.
//
// staticcheck's 43 are almost entirely internal/wallet's secp256k1 key handling on deprecated
// crypto/elliptic APIs. That is a RECORDED decision (Architext decision
// secp256k1-deprecated-stdlib-apis): Go's replacements target NIST curves, secp256k1 is not one, so
// the standard-library migration path does not apply. The suppressions are per line with stated
// reasons, which is the right shape -- but nothing stopped the count growing, and a reader taking a
// green `just lint` as evidence of no deprecated crypto would have been wrong (#377).
const (
	maxNolintStaticcheck = 43
	maxNolintOther       = 6
)

func TestSlopRatchet_LintSuppressionsDoNotGrow(t *testing.T) {
	t.Parallel()

	counts := map[string]int{}
	for _, path := range trackedFiles(t) {
		if !strings.HasSuffix(path, ".go") {
			continue
		}
		// This file NAMES the directive in its own prose and error strings. Counting those would
		// make the ratchet fail on itself, which is the same "prose is not a marker" distinction the
		// docs scanner needs.
		if filepath.Base(path) == "slop_ratchets_test.go" {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(src), "\n") {
			idx := strings.Index(line, "//nolint:")
			if idx < 0 {
				continue
			}
			if strings.Contains(line[idx:], "staticcheck") {
				counts["staticcheck"]++
			} else {
				counts["other"]++
			}
		}
	}
	if counts["staticcheck"] > maxNolintStaticcheck {
		t.Errorf("//nolint:staticcheck directives: %d, ratchet allows %d.\n\n"+
			"Each one accepts a finding. The secp256k1 deprecations are a recorded decision; a NEW\n"+
			"suppression is not covered by it and needs its own reason -- or the finding fixed.",
			counts["staticcheck"], maxNolintStaticcheck)
	}
	if counts["other"] > maxNolintOther {
		t.Errorf("//nolint directives for other linters: %d, ratchet allows %d.\n\n"+
			"Suppressing a linter is a decision. Make it explicitly, or fix the finding.",
			counts["other"], maxNolintOther)
	}
}
