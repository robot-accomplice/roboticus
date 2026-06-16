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
		"Test (ubuntu-latest)",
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
		"uses: golangci/golangci-lint-action@v9",
		"version: v2.12.2",
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("CI workflow missing golangci-lint marker %q", marker)
		}
	}
	if strings.Contains(workflow, "version: v2.11.4") {
		t.Fatal("CI workflow still pins stale golangci-lint v2.11.4")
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
		"build/ci/roboticus-${goos}-${goarch}${suffix}",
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

	required := []string{
		"os: [ubuntu-latest, macos-latest, windows-latest]",
		"if: matrix.os == 'ubuntu-latest'",
		"if: matrix.os == 'macos-latest'",
		"if: matrix.os == 'windows-latest'",
		"run: go test -timeout 20m ./...",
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
