package updatecmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

func TestRunInstallCleanup_ReconcilesUpdaterState(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)

	configPath := filepath.Join(home, ".roboticus", "roboticus.toml")
	providersPath := filepath.Join(home, ".roboticus", "providers.toml")
	skillsDir := filepath.Join(home, ".roboticus", "skills")
	if err := os.MkdirAll(skillsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(providersPath, []byte("[providers.openai]\nurl = \"https://api.openai.com\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillsDir, "hello.md"), []byte("# Hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	summary, err := RunInstallCleanup(context.Background(), configPath, "v1.0.8")
	if err != nil {
		t.Fatalf("RunInstallCleanup: %v", err)
	}
	if !hasRepairAction(summary, "updater_state", "repaired") {
		t.Fatalf("expected updater_state repaired action, got %#v", summary.Actions)
	}

	second, err := RunInstallCleanup(context.Background(), configPath, "v1.0.8")
	if err != nil {
		t.Fatalf("RunInstallCleanup second pass: %v", err)
	}
	if !hasRepairAction(second, "updater_state", "healthy") {
		t.Fatalf("expected idempotent updater_state healthy action, got %#v", second.Actions)
	}
}

func TestCleanupStaleSidecars_RemovesOldFiles(t *testing.T) {
	dir := t.TempDir()
	execPath := filepath.Join(dir, "roboticus.exe")
	if err := os.WriteFile(execPath, []byte("current"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(execPath+".old", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(execPath+".old-20260428-120000.000000", []byte("older"), 0o600); err != nil {
		t.Fatal(err)
	}

	var summary RepairSummary
	cleanupStaleSidecars(execPath, &summary)
	if !hasRepairAction(summary, "stale_sidecars", "repaired") {
		t.Fatalf("expected stale_sidecars repaired action, got %#v", summary.Actions)
	}
	if _, err := os.Stat(execPath + ".old"); !os.IsNotExist(err) {
		t.Fatalf("canonical sidecar still exists or unexpected stat error: %v", err)
	}
	if _, err := os.Stat(execPath + ".old-20260428-120000.000000"); !os.IsNotExist(err) {
		t.Fatalf("timestamped sidecar still exists or unexpected stat error: %v", err)
	}
}

func TestCleanupStaleSidecars_ManualActionNamesBlockedPathsAndCommand(t *testing.T) {
	dir := t.TempDir()
	execPath := filepath.Join(dir, "roboticus.exe")
	if err := os.WriteFile(execPath, []byte("current"), 0o755); err != nil {
		t.Fatal(err)
	}
	blocked := execPath + ".old"
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}

	var summary RepairSummary
	cleanupStaleSidecars(execPath, &summary)
	action := findRepairAction(summary, "stale_sidecars")
	if action == nil {
		t.Fatalf("expected stale_sidecars action, got %#v", summary.Actions)
	}
	if action.Status != "needs_manual_action" {
		t.Fatalf("status = %q, want needs_manual_action", action.Status)
	}
	if !strings.Contains(action.Detail, blocked) {
		t.Fatalf("detail %q missing blocked path %q", action.Detail, blocked)
	}
	if !strings.Contains(action.SuggestedCommand, blocked) {
		t.Fatalf("suggested command %q missing blocked path %q", action.SuggestedCommand, blocked)
	}
	if !strings.Contains(strings.ToLower(action.SuggestedCommand), "stop roboticus") {
		t.Fatalf("suggested command %q missing stop prerequisite", action.SuggestedCommand)
	}
	if !strings.Contains(strings.ToLower(action.Detail), "rerun `roboticus upgrade all`") {
		t.Fatalf("detail %q missing preferred rerun guidance", action.Detail)
	}
	if !strings.Contains(strings.ToLower(action.Detail), "running roboticus daemon") {
		t.Fatalf("detail %q missing likely running-daemon/process cause", action.Detail)
	}
}

func TestPrintRepairActions_DeduplicatesStaleSidecarManualAction(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "roboticus.exe.old")
	actions := []RepairAction{
		{
			Name:             "stale_sidecars",
			Status:           "needs_manual_action",
			Detail:           "removed some sidecars; blocked sidecars may be held by a running Roboticus daemon or another process. Stop Roboticus and rerun `roboticus upgrade all`; if still blocked, use the fallback command. Blocked sidecars: " + blocked + " (remove failed: access denied)",
			SuggestedCommand: "Stop Roboticus, then run in an elevated PowerShell: Remove-Item -LiteralPath '" + blocked + "' -Force",
		},
		{
			Name:             "stale_sidecars",
			Status:           "needs_manual_action",
			Detail:           "blocked sidecars may be held by a running Roboticus daemon or another process. Stop Roboticus and rerun `roboticus upgrade all`; if still blocked, use the fallback command. Blocked sidecars: " + blocked + " (remove failed: access denied)",
			SuggestedCommand: "Stop Roboticus, then run in an elevated PowerShell: Remove-Item -LiteralPath '" + blocked + "' -Force",
		},
	}
	var out bytes.Buffer
	printed := map[string]struct{}{}
	printRepairActions(&out, actions[:1], printed, true)
	printRepairActions(&out, actions[1:], printed, false)

	if got := strings.Count(out.String(), "Repair: stale_sidecars needs manual action"); got != 1 {
		t.Fatalf("manual-action repair printed %d times, want 1:\n%s", got, out.String())
	}
	if got := strings.Count(out.String(), "Repair command:"); got != 1 {
		t.Fatalf("repair command printed %d times, want 1:\n%s", got, out.String())
	}
}

func hasRepairAction(summary RepairSummary, name, status string) bool {
	for _, action := range summary.Actions {
		if action.Name == name && action.Status == status {
			return true
		}
	}
	return false
}

func findRepairAction(summary RepairSummary, name string) *RepairAction {
	for i := range summary.Actions {
		if summary.Actions[i].Name == name {
			return &summary.Actions[i]
		}
	}
	return nil
}
