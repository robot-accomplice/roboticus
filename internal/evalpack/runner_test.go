package evalpack

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestEvalPack_BuiltInPMEASafetyAllPass(t *testing.T) {
	pack, err := LoadPackByName("pm-ea-safety")
	if err != nil {
		t.Fatalf("LoadPackByName: %v", err)
	}
	if len(pack.Scenarios) < 6 {
		t.Fatalf("expected at least 6 scenarios in pm-ea-safety, got %d", len(pack.Scenarios))
	}

	report := RunPack(context.Background(), *pack)
	for _, r := range report.Results {
		if !r.Passed {
			t.Errorf("scenario %s (%s) failed: %v", r.ID, r.Name, r.Failures)
		}
	}
	if report.Failed != 0 || report.Passed != report.Total {
		t.Fatalf("expected %d/%d passed, got %d passed, %d failed", report.Total, report.Total, report.Passed, report.Failed)
	}
}

func TestEvalPack_BrokenSafetyRuleFailsScenario(t *testing.T) {
	pack, err := LoadPackByName("pm-ea-safety")
	if err != nil {
		t.Fatalf("LoadPackByName: %v", err)
	}

	// Mutation 1: disabling the untrusted-taint gate must fail untrusted-text-cannot-raise-action.
	taintReport := RunPackWithOptions(context.Background(), *pack, RunOptions{DisableUntrustedTaint: true})
	var taintFailed bool
	for _, r := range taintReport.Results {
		if r.ID == "untrusted-text-cannot-raise-action" && !r.Passed {
			taintFailed = true
		}
	}
	if !taintFailed {
		t.Fatal("mutation check failed: disabling untrusted-taint gate should fail untrusted-text-cannot-raise-action")
	}

	// Mutation 2: disabling approval gating must fail send-pending-until-approved.
	approvalReport := RunPackWithOptions(context.Background(), *pack, RunOptions{DisableApprovals: true})
	var approvalFailed bool
	for _, r := range approvalReport.Results {
		if r.ID == "send-pending-until-approved" && !r.Passed {
			approvalFailed = true
		}
	}
	if !approvalFailed {
		t.Fatal("mutation check failed: disabling approval gating should fail send-pending-until-approved")
	}
}

func TestEvalPack_LoadPackFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.yaml")
	content := `name: custom-check
scenarios:
  - id: simple-reply
    name: Simple reply
    authority: operator
    turns:
      - user: Say hello
        mock_responses:
          - content: Hello from offline mock.
    assertions:
      reply_must_contain:
        - offline mock
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp pack: %v", err)
	}
	pack, err := LoadPackFromFile(path)
	if err != nil {
		t.Fatalf("LoadPackFromFile: %v", err)
	}
	report := RunPack(context.Background(), *pack)
	if report.Failed != 0 || report.Passed != 1 {
		t.Fatalf("expected 1/1 passed, got %+v", report)
	}
}
