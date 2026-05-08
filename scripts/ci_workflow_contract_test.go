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

func TestCIWorkflowFullJobsSkipOnlyDevelopToMainPromotionPR(t *testing.T) {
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

	promotionSkip := "if: github.event_name != 'pull_request' || github.base_ref != 'main' || github.head_ref != 'develop'"
	if got, want := strings.Count(workflow, promotionSkip), 8; got != want {
		t.Fatalf("promotion-only skip guard count = %d, want %d", got, want)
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
		if !strings.Contains(jobBlock, promotionSkip) {
			t.Fatalf("CI job %s does not carry exact promotion-only skip guard", job)
		}
	}
}
