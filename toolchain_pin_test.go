package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// go.mod's Go version and the golangci-lint pin in CI are COUPLED, and nothing said so.
//
// golangci-lint refuses to load its configuration when the Go version it was built with is
// lower than the version the module targets: "the Go language version (go1.26) used to build
// golangci-lint is lower than the targeted Go version (1.27.0)". It exits 3 before linting a
// single file, and because Lint gates every downstream job, one stale pin skips nine of them.
//
// That is not hypothetical. Moving go.mod from 1.26.5 to 1.27.0 broke CI's v2.12.2 pin on the
// first run, and the identical error had already appeared locally, where a stale golangci-lint
// at ~/go/bin shadowed a newer installed one. Same coupling, two places, neither stated.
//
// This pins the pair. Move either and the test fails, which is the point: whoever bumps the
// toolchain has to decide about the linter rather than discover it from a red CI run.
func TestToolchainAndLinterPinMoveTogether(t *testing.T) {
	t.Parallel()

	const (
		wantGo    = "1.27.0"
		wantLint  = "v2.13.1"
		builtWith = "go1.27.0" // the Go version golangci-lint v2.13.1 is built with
	)

	gomod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	goRe := regexp.MustCompile(`(?m)^go (\d+\.\d+(?:\.\d+)?)\s*$`)
	gm := goRe.FindSubmatch(gomod)
	if gm == nil {
		t.Fatal("go.mod has no `go <version>` directive this test can read, so the coupling it " +
			"guards is unverifiable and this gate now checks nothing")
	}
	gotGo := string(gm[1])

	ci, err := os.ReadFile(".github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	// Anchored to the golangci-lint action so an unrelated `version:` key cannot satisfy it.
	lintRe := regexp.MustCompile(`(?s)golangci/golangci-lint-action@[^\n]*\n.*?version:\s*(v[\d.]+)`)
	lm := lintRe.FindSubmatch(ci)
	if lm == nil {
		t.Fatal("ci.yml no longer pins a golangci-lint version where this test looks for it: the " +
			"workflow moved and this gate stopped checking the coupling")
	}
	gotLint := string(lm[1])

	if gotGo != wantGo || gotLint != wantLint {
		t.Errorf("toolchain pins moved: go.mod targets %s and CI pins golangci-lint %s, "+
			"expected %s and %s.\n\n"+
			"These are coupled. golangci-lint exits 3 without linting anything when the Go "+
			"version it was BUILT with (%s for %s) is lower than the version go.mod targets, "+
			"and Lint gates every downstream job.\n\n"+
			"If you moved go.mod, confirm the pinned golangci-lint is built with that Go "+
			"version or later, bump the pin, and update the constants here. If you moved the "+
			"pin alone, say why in the commit.",
			gotGo, gotLint, wantGo, wantLint, builtWith, wantLint)
	}

	// A pin without a `v` prefix resolves to a different thing in the action; catch it here
	// rather than in a CI run.
	if !strings.HasPrefix(gotLint, "v") {
		t.Errorf("golangci-lint pin %q has no leading v", gotLint)
	}
}
