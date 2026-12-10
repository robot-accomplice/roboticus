package scripts_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCIWorkflowPromotionControlIsExactShapeAndExactSHA(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "ci.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	workflow := string(raw)

	required := []string{
		"actions: read",
		"pull-requests: read",
		"promotion-control:",
		"name: Promotion Control",
		"if: github.event_name == 'pull_request' && github.base_ref == 'main' && github.head_ref == 'develop'",
		"PROMOTION_HEAD_SHA: ${{ github.event.pull_request.head.sha }}",
		"--workflow ci.yml",
		"--branch develop",
		`--commit "${PROMOTION_HEAD_SHA}"`,
		"--event push",
		`.headSha == \"${PROMOTION_HEAD_SHA}\"`,
		"Missing develop CI evidence",
		"required_jobs=(",
		"Test (ubuntu-latest, db)",
		"Test (ubuntu-latest, rest-1)",
		"Test (ubuntu-latest, rest-2)",
		"Test (macos-latest)",
		"Test (windows-latest)",
		"Security (govulncheck)",
		"Validate promotion control files",
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("CI workflow missing promotion-control marker %q", marker)
		}
	}
}

func TestCIWorkflowPinsReleaseGateGolangCILintVersion(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "ci.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	workflow := string(raw)

	required := []string{
		"uses: golangci/golangci-lint-action@ba0d7d2ec06a0ea1cb5fa41b2e4a3ab91d21278a",
		"version: v2.14.0",
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("CI workflow missing golangci-lint marker %q", marker)
		}
	}
	for _, stale := range []string{"version: v2.11.4", "version: v2.12.2", "version: v2.13.1"} {
		if strings.Contains(workflow, stale) {
			t.Fatalf("CI workflow still pins stale golangci-lint %q", stale)
		}
	}

	// THE PIN IS COUPLED TO go.mod, and that was learned the hard way rather than declared.
	//
	// golangci-lint refuses to load its configuration when the Go version it was BUILT with is
	// lower than the version the module targets, and exits 3 without linting a single file:
	// "the Go language version (go1.26) used to build golangci-lint is lower than the targeted
	// Go version (1.27.0)". Lint gates every downstream job, so one stale pin skipped nine of
	// them on the first CI run this branch ever had. The identical error appeared locally at the
	// same time, from a stale golangci-lint shadowing a newer one on PATH: same coupling, two
	// environments, stated nowhere.
	//
	// Asserted here rather than in a second file. A version pin duplicated across two tests is
	// the same defect this suite already names elsewhere, where a third hand-written copy of a
	// vocabulary is how the first two came to disagree.
	const (
		pinnedGo        = "1.27.5"
		lintBuiltWithGo = "go1.27.1" // what v2.14.0 is built with; it reads 1.27.5 export data
	)
	gomodRaw, err := os.ReadFile(filepath.Join(testDir, "..", "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	if !strings.Contains(string(gomodRaw), "\ngo "+pinnedGo+"\n") {
		t.Fatalf("go.mod no longer targets Go %s.\n\n"+
			"The golangci-lint pin above (v2.14.0, built with %s) is chosen for that target. "+
			"Confirm the pinned linter is built with the new Go version or later, bump the pin, "+
			"and update both constants here. Discovering this from a red CI run costs the whole "+
			"downstream matrix, because Lint gates it.", pinnedGo, lintBuiltWithGo)
	}
}

func TestCIWorkflowCrossCompilesAllSupportedReleasePlatforms(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "ci.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	workflow := string(raw)

	required := []string{
		"Cross-compile supported platforms",
		"linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64",
		`if [ "${goos}" = "windows" ]; then`,
		`GOOS="${goos}" GOARCH="${goarch}" go build -trimpath`,
		"build/ci/kopos-${goos}-${goarch}${suffix}",
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("CI workflow missing cross-platform compile marker %q", marker)
		}
	}
}

func TestCIWorkflowRunsUnitTestsOnAllSupportedOSFamilies(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "ci.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	workflow := string(raw)

	// The ubuntu leg is sharded: internal/db gets a dedicated runner (it alone consumed
	// 1707-1800s under race+atomic coverage and blew the 30m ceiling on 2026-08-25) and the
	// remaining packages split round-robin across two more. The pins below are what keep that
	// structure from quietly collapsing back to one leg -- or losing an OS family.
	required := []string{
		"os: ubuntu-latest",
		"os: macos-latest",
		"os: windows-latest",
		"shard: db",
		"shard: rest-1",
		"shard: rest-2",
		"if: matrix.os == 'ubuntu-latest' && matrix.shard == 'db'",
		"if: matrix.os == 'ubuntu-latest' && matrix.shard != 'db'",
		"if: matrix.os == 'macos-latest'",
		"if: matrix.os == 'windows-latest'",
		"run: go test -timeout 20m ./...",
		"grep -v '^kopos/internal/db'",
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("CI workflow missing supported-OS test marker %q", marker)
		}
	}
}

func TestCIWorkflowFullJobsSkipOnPromotionPROrConfirmedTreeReuse(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "ci.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	// Normalize CRLF -> LF: this guard is matched as a multi-line pattern with
	// "\n", and on a Windows checkout (core.autocrlf) the YAML arrives with "\r\n",
	// which made the count drop to 0. Line endings are a checkout artifact, not
	// part of the workflow contract under test.
	workflow := strings.ReplaceAll(string(raw), "\r\n", "\n")

	// The original promotion-only line still appears on each guard, but the 8
	// heavy jobs now ALSO skip on a confirmed main-push tree-reuse (the gate's
	// `reuse` output). The exact combined guard each heavy job carries is the
	// promotion-only condition AND the not-reuse condition, on two lines under a
	// YAML block scalar (`if: |`).
	heavyGuard := "if: |\n" +
		"      (github.event_name != 'pull_request' || github.base_ref != 'main' || github.head_ref != 'develop') &&\n" +
		"      needs.tree-reuse-gate.outputs.reuse != 'true'"
	if got, want := strings.Count(workflow, heavyGuard), 8; got != want {
		t.Fatalf("combined promotion+tree-reuse skip guard count = %d, want %d", got, want)
	}

	// The tree-reuse gate job itself must exist, only run on the same
	// promotion-PR-excluding condition, and expose a `reuse` output the heavy
	// jobs gate on. Without these the combined guard above would reference an
	// undefined need and the gate could never skip the matrix.
	gateMarkers := []string{
		"tree-reuse-gate:",
		"name: Tree-Reuse Gate",
		"reuse: ${{ steps.gate.outputs.reuse }}",
		`TARGET_TREE="$(git rev-parse HEAD^{tree})"`,
		"bash scripts/ci-genuine-run.sh",
		"bash scripts/ci-reuse-match.sh",
		`echo "reuse=true" >> "$GITHUB_OUTPUT"`,
		`echo "reuse=false" >> "$GITHUB_OUTPUT"`,
	}
	for _, marker := range gateMarkers {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("CI workflow missing tree-reuse-gate marker %q", marker)
		}
	}

	for _, job := range []string{
		"lint:",
		"test:",
		"test-integration:",
		"fuzz:",
		"soak-fuzz:",
		"architecture:",
		"build:",
		"security:",
	} {
		jobIndex := strings.Index(workflow, "\n  "+job)
		if jobIndex < 0 {
			t.Fatalf("CI workflow missing job %s", job)
		}
		nextJobIndex := strings.Index(workflow[jobIndex+1:], "\n  #")
		jobBlock := workflow[jobIndex:]
		if nextJobIndex >= 0 {
			jobBlock = workflow[jobIndex : jobIndex+1+nextJobIndex]
		}
		if !strings.Contains(jobBlock, heavyGuard) {
			t.Fatalf("CI job %s does not carry exact combined promotion+tree-reuse skip guard", job)
		}
		// Each heavy job must directly need the gate so it can reference its
		// `reuse` output (a transitive need is not addressable in `needs.*`).
		if !strings.Contains(jobBlock, "needs: [tree-reuse-gate") {
			t.Fatalf("CI job %s does not directly need tree-reuse-gate", job)
		}
	}
}
