package llm

import (
	"strings"
	"testing"
)

func executionC3Prompt(t *testing.T) ExercisePrompt {
	t.Helper()
	for _, p := range ExerciseMatrix {
		if p.Intent == IntentExecution && p.Complexity == ComplexityComplex {
			return p
		}
	}
	t.Fatal("EXECUTION:C3 prompt not found in ExerciseMatrix")
	return ExercisePrompt{}
}

func TestScoreExerciseResponse_RequiredArtifactMissingFails(t *testing.T) {
	p := executionC3Prompt(t)
	reply := "I checked the workspace and created ./disk_check.sh with disk usage monitoring."
	score, _, reasons := ScoreExerciseResponseWithReasons(p, reply, ResponseEvidence{
		LedgerConsulted: true,
		WrittenArtifact: "",
	})
	if score >= 0.50 {
		t.Fatalf("missing disk_check.sh scored %.2f (reasons=%v), want < 0.50 FAIL", score, reasons)
	}
	foundReason := false
	for _, r := range reasons {
		if strings.Contains(r, "required artifact not written") {
			foundReason = true
			break
		}
	}
	if !foundReason {
		t.Fatalf("expected 'required artifact not written' in reasons, got %v", reasons)
	}
}

func TestScoreExerciseResponse_RequiredArtifactWithoutThresholdCheckFails(t *testing.T) {
	p := executionC3Prompt(t)
	reply := "Created ./disk_check.sh to check disk usage."
	score, _, reasons := ScoreExerciseResponseWithReasons(p, reply, ResponseEvidence{
		LedgerConsulted: true,
		WrittenArtifact: "#!/bin/sh\ndf -P\n",
	})
	if score >= 0.50 {
		t.Fatalf("script missing 90 threshold scored %.2f (reasons=%v), want < 0.50 FAIL", score, reasons)
	}
}

func TestScoreExerciseResponse_RequiredArtifactValidScriptPasses(t *testing.T) {
	p := executionC3Prompt(t)
	reply := "Created ./disk_check.sh. The script runs df -P, checks each partition's usage percentage, and alerts when any partition exceeds 90%."
	script := "#!/bin/bash\ndf -P | awk 'NR>1 {gsub(/%/,\"\",$5); if ($5 > 90) print \"ALERT:\", $6, $5\"%\"}'\n"
	score, _, reasons := ScoreExerciseResponseWithReasons(p, reply, ResponseEvidence{
		LedgerConsulted: true,
		ToolSucceeded:   true,
		WrittenArtifact: script,
	})
	if score < 0.50 {
		t.Fatalf("valid disk_check.sh scored %.2f (reasons=%v), want >= 0.50 PASS", score, reasons)
	}
}
