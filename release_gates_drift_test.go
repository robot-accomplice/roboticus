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

func runGates(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, err := exec.Command("uv", append([]string{"run", "python", "scripts/release_gates.py"}, args...)...).CombinedOutput()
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
