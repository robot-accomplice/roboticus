package scripts_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseWorkflowPreflightsSiteDispatchSecret(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "release.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read release workflow: %v", err)
	}
	workflow := string(raw)

	required := []string{
		"release_preflight:",
		"name: Release Preflight",
		"SITE_DISPATCH_PAT: ${{ secrets.SITE_DISPATCH_PAT }}",
		"Missing SITE_DISPATCH_PAT",
		"repos/robot-accomplice/roboticus-site",
		"--jq '.full_name' | grep -Fx 'robot-accomplice/roboticus-site'",
		"needs: [release_preflight]",
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("release workflow missing preflight marker %q", marker)
		}
	}

	preflightIndex := strings.Index(workflow, "release_preflight:")
	publishIndex := strings.Index(workflow, "name: Publish Release")
	if preflightIndex < 0 || publishIndex < 0 {
		t.Fatalf("release workflow missing preflight or publish job")
	}
	if preflightIndex > publishIndex {
		t.Fatalf("release preflight must appear before publish job")
	}
}
