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
// docs/configuration.md and docs/wiki/** were converted in full (KOP-140 (#376)). What remains is comments and
// internal documentation, where the cost of a mass rewrite exceeds the benefit - verified: only 11
// occurrences sit inside Go string literals and NONE reaches a fmt.Print*, a .Msg( or a cobra help
// field, so no user-facing runtime output is affected.
const (
	maxEmDashesGo    = 3827
	maxEmDashesMd    = 1876
	maxEmDashesOther = 1103
)

// codeGraphIndex is generated: it copies the Go doc comments into the Architext data, so each
// em-dash in it is also an em-dash in a .go file that the Go budget already counts. Counting the
// copy as well charged 478 em-dashes to the "other" budget when the index was added, with no new
// prose. Fix an em-dash in the Go source and the regenerated index loses it too.
const codeGraphIndex = "docs/architext/data/code-graph.json"

// oversizedGoFiles are the non-test Go files over the ~500-line cap that architecture_rules §6.1
// sets, each frozen at the length it had when it was listed. Splitting them is real refactoring
// work with real regression risk, so the cap is held where it is rather than waived: no NEW file
// may cross it, no listed file may GROW, and each release should take a few down.
//
// PER FILE, not a count, because a count could not see the thing it exists to prevent. As a bare
// total this ratchet sat at 13 while internal/agent/loop.go grew from 549 to 561 lines in a change
// that split loop_think.go and config_repair.go for this very cap: the file the author forgot was
// invisible to the gate, because the total had not moved. A ceiling per file makes any growth of
// any listed file fail, which is what the convention actually says.
var oversizedGoFiles = map[string]int{
	"internal/db/schema_ddl.go":                  1071, // one contiguous DDL corpus; splitting it splits the schema
	"internal/core/config_subsystems.go":         698,
	"internal/llm/tool_parsing.go":               652,
	"internal/daemon/daemon_heartbeats.go":       613,
	"internal/agent/tools/memory_recall.go":      580,
	"cmd/configcmd/setup.go":                     537,
	"internal/agent/memory/scratchpad.go":        519,
	"internal/mechanic/plugins_skills_domain.go": 511,
}

const goFileLineCap = 500

// countLines counts a file's lines the way `wc -l` and every editor do: a trailing newline ENDS the
// last line, it does not begin an empty one. The frozen ceilings above are the numbers a reader gets
// from wc, so the measurement has to agree with them.
func countLines(src string) int {
	if src == "" {
		return 0
	}
	return len(strings.Split(strings.TrimSuffix(src, "\n"), "\n"))
}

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
		if relPath(t, path) == codeGraphIndex {
			continue
		}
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

func TestSlopRatchet_OversizedFilesDoNotGrow(t *testing.T) {
	t.Parallel()

	measured := map[string]int{}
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
		lines := countLines(string(src))
		if lines <= goFileLineCap {
			continue
		}
		measured[rel] = lines
		ceiling, listed := oversizedGoFiles[rel]
		if !listed {
			t.Errorf("%s is %d lines, over the %d-line cap, and is not one of the files this ratchet froze.\n\n"+
				"architecture_rules §6.1 caps a file at one dominant responsibility, and the line count is\n"+
				"the proxy. Split it by responsibility into a companion file in the same package; adding it\n"+
				"to the frozen list instead is how a ratchet becomes a comment.", rel, lines, goFileLineCap)
			continue
		}
		if lines > ceiling {
			t.Errorf("%s is %d lines, over its frozen ceiling of %d.\n\n"+
				"A file already past the cap may not grow. Split it, or move the addition into a companion\n"+
				"file in the same package.", rel, lines, ceiling)
		}
	}
	// A file that came down under the cap must leave the list, or it may silently grow back to its
	// old ceiling and this ratchet would call that fine.
	for rel, ceiling := range oversizedGoFiles {
		if _, stillOver := measured[rel]; !stillOver {
			t.Errorf("%s is no longer over the %d-line cap: remove its %d-line entry from oversizedGoFiles.",
				rel, goFileLineCap, ceiling)
		}
	}
}

// Lint-suppression budgets, per linter. A //nolint directive is a decision to accept a finding, and
// accepting one silently is how a green lint stops meaning anything.
//
// LOWERED 51 -> 13 on 2026-11-27 (KOP-426). Until then most staticcheck suppressions were
// internal/wallet's hand-rolled secp256k1 on deprecated crypto/elliptic APIs, under the Architext
// decision secp256k1-deprecated-stdlib-apis. That decision is now SUPERSEDED by
// secp256k1-decred-library: the wallet signs with decred dcrec/secp256k1/v4, the custom curve is
// deleted, and internal/wallet has no suppressions left. The 13 that remain are the daemon and voice
// SA4023 platform-stub sites described below and test-only store fakes. The history below is kept
// because the lessons in it do not depend on the wallet code.
//
// History: staticcheck's 45 were almost entirely the wallet secp256k1 suppressions (KOP-141 (#377)).
//
// RAISED 43 -> 45 on 2026-08-24, and the reason matters more than the number. The 43 was measured
// while `just lint` could not run at all: a stale golangci-lint 2.12.2 at ~/go/bin shadowed the
// installed 2.13.1, and ~/go/bin precedes /opt/homebrew/bin. So the ceiling was frozen against a
// linter that was reporting nothing. With the correct binary the same tree reports two further
// SA1019 findings, both `&ecdsa.PublicKey{Curve: curve, X: x, Y: y}` in secp256k1_test.go. They are
// not new debt and not a new decision: they are the same recorded secp256k1 decision, previously
// invisible. ParseUncompressedPublicKey was checked against the Go 1.27 source rather than assumed
// -- it accepts P224/P256/P384/P521 only and returns "curve not supported" otherwise
// (crypto/ecdsa/ecdsa.go:120), so there is no migration to take.
//
// The lesson generalises past this ratchet: a ceiling is only as trustworthy as the instrument that
// measured it, and this one was measured with a blind instrument for an unknown period.
//
// RAISED 45 -> 51 on 2026-08-24, for three SA4023 sites (two directives each: SA4023 reports
// at the call AND at the comparison, so suppressing one leaves the other) the LINUX build reports and macOS does
// not: control.go, daemon_service.go and macos_speech.go each call a platform stub that always
// returns an error, so `err != nil` is provably always true off darwin. The calls are
// unreachable there because of a runtime.GOOS guard, and that is a DOCUMENTED design choice --
// launchctl_other.go states that build tags were considered and rejected because they would
// fragment the control logic across files for one OS-specific path. Splitting these would
// refactor against a settled decision, so they are suppressed with a pointer to it.
//
// They surfaced only when CI ran on Linux for the first time. A single-platform lint run cannot
// see a finding that exists only in another platform's build.
//
// LOWERED 6 -> 0 on 2026-11-20. All six "other" directives were inert. The repository has no
// golangci configuration file, so golangci-lint runs its DEFAULT linter set: errcheck, govet,
// ineffassign, staticcheck and unused. Neither gosec nor nilerr is in it, so no gosec or nilerr
// finding could ever have been raised, and nothing was being suppressed. Removing all six leaves
// `golangci-lint run` at 0 issues on every affected package. The stated reasons were kept as plain
// comments, because the reasons were real even though the directives did nothing.
//
// The budget is now 0 and that is the honest number: while no linter outside the default set is
// enabled, any //nolint for one of them is decoration. If gosec or another linter is enabled later,
// this gate fires on the first suppression, which is the point -- raise it then, with the reason.
const (
	maxNolintStaticcheck = 13
	maxNolintOther       = 0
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
			"Each one accepts a finding. A NEW suppression needs its own reason -- or the finding fixed.",
			counts["staticcheck"], maxNolintStaticcheck)
	}
	if counts["other"] > maxNolintOther {
		t.Errorf("//nolint directives for other linters: %d, ratchet allows %d.\n\n"+
			"Suppressing a linter is a decision. Make it explicitly, or fix the finding.",
			counts["other"], maxNolintOther)
	}
}
