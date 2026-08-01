package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The gate registry is the single source for every release gate's command. These two tests are
// what stop it becoming a fourth opinion alongside ci.yml, the justfile and the prose runbook.
//
// The cost of not having them is measured, not hypothetical: on 2026-08-01 the justfile ran
// `go test ./...` where ci.yml runs `go test -race`, so a data race in internal/proc sat green
// locally for the life of the test and red in CI, and reached a release candidate. A gate that
// is weaker than CI is not a weaker gate. It is a gate that always passes.

// runGates drives the registry, skipping when the toolchain to drive it is absent.
//
// The LookPath guard mirrors scripts/soak_baseline_test.go, which had the convention already;
// this test broke it. Without the guard these ran in `package main` at the repo root -- the
// package all three Test matrix jobs execute via `go test ./...` -- while nothing in .github/
// installs uv. So CI went red on every OS the moment the branch was pushed, and CI red = no
// go-live.
//
// Worse than red: CombinedOutput returns an EMPTY buffer when the binary is missing, so the
// failure read "a release gate has drifted from ci.yml:" with nothing after the colon. Six
// months on, that sends a reader diffing ci.yml against the registry for a defect that does
// not exist, because the real fault -- missing toolchain -- was swallowed into an empty %s.
// Distinguishing "could not run" from "drifted" is the point; a gate that cannot say which is
// worse than one that does not run.
func runGates(t *testing.T, args ...string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skipf("uv is not installed on this host, so the gate registry cannot be driven: %v", err)
	}
	out, err := exec.Command("uv", append([]string{"run", "python", "scripts/release_gates.py"}, args...)...).CombinedOutput()
	if err != nil && len(strings.TrimSpace(string(out))) == 0 {
		t.Fatalf("the gate registry produced NO output and failed to run (%v). This is a "+
			"toolchain or script failure, NOT a drifted gate -- do not go looking in ci.yml.", err)
	}
	return string(out), err
}

// TestReleaseGatesMatchCI fails when a CI-mirrored gate's command no longer appears in ci.yml.
// String equality is deliberate: the failure mode is a command that drifted by a flag, and that
// is exactly what string equality catches. A semantic comparison would need a YAML and shell
// model, and would not have caught the -race omission any better.
func TestReleaseGatesMatchCI(t *testing.T) {
	out, err := runGates(t, "--parity")
	if err != nil {
		t.Fatalf("a release gate has drifted from ci.yml:\n%s", out)
	}
}

// TestReleaseRunbookIsNotStale keeps the runbook generated rather than hand-maintained, the same
// way docs/CONFIG.md is already gated. A hand-copied runbook is how the gates came to live in
// four places that disagreed.
func TestReleaseRunbookIsNotStale(t *testing.T) {
	before, err := exec.Command("git", "diff", "--stat", "--", "docs/release-runbook.md").Output()
	if err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	if strings.TrimSpace(string(before)) != "" {
		t.Skip("docs/release-runbook.md already has uncommitted edits; cannot judge staleness")
	}
	if out, err := runGates(t, "--emit-runbook"); err != nil {
		t.Fatalf("regenerating the runbook failed:\n%s", out)
	}
	after, err := exec.Command("git", "diff", "--stat", "--", "docs/release-runbook.md").Output()
	if err != nil {
		t.Fatalf("git diff: %v", err)
	}
	if strings.TrimSpace(string(after)) != "" {
		t.Fatalf("docs/release-runbook.md is stale against the gate registry. "+
			"Run `just gen-release-runbook` and commit.\n%s", after)
	}
}
