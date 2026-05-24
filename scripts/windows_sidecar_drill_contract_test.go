package scripts_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsSidecarDrillScriptProducesEvidenceBundle(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	scriptPath := filepath.Join(testDir, "run-windows-sidecar-drill.ps1")
	data, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read %s: %v", scriptPath, err)
	}
	text := string(data)

	required := []string{
		`[ValidateSet("Auto", "Natural", "Synthetic")]`,
		`[switch]$AllowSynthetic`,
		`This drill must run on Windows.`,
		`roboticus-v1.1.0-windows-sidecar-evidence`,
		`roboticus-upgrade-sidecar-before.txt`,
		`roboticus-upgrade-sidecar-after-stop.txt`,
		`roboticus-upgrade-sidecar-final-check.txt`,
		`roboticus-windows-sidecar-summary.txt`,
		`Compress-Archive -Path $EvidenceRoot -DestinationPath $zipPath -Force`,
		`Resolve-RoboticusProofBinary`,
		`go build -o $proofBin .`,
		`Repair: stale_sidecars needs manual action`,
		"Stop Roboticus and rerun ``roboticus upgrade all``",
		`Stop Roboticus, then run in an elevated PowerShell`,
		`Repair command: Stop Roboticus, then run in an elevated PowerShell: Remove-Item`,
		`git rev-parse HEAD`,
		`Sidecar path: $Sidecar`,
		`Final sidecar exists: $finalExists`,
	}
	for _, marker := range required {
		if !strings.Contains(text, marker) {
			t.Fatalf("Windows sidecar drill missing marker %q", marker)
		}
	}
}
