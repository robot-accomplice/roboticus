package updatecmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// KOP-391: FIRMWARE.toml [approvals] was never enforced. The enforced settings are
// approvals.spend_threshold and approvals.require_confirmation in roboticus.toml. roboticus update moves
// a value an operator changed from the old default, so the operator's intent becomes a real gate,
// and removes the table, so the boot advisory stops.

const firmwareRules = "[rules]\nmust = [\"be kind\"]\n"

func writeMigrationFixture(t *testing.T, roboticus, firmware string) (configPath, firmwarePath string) {
	t.Helper()
	dir := t.TempDir()
	configPath = filepath.Join(dir, "roboticus.toml")
	firmwarePath = filepath.Join(dir, "FIRMWARE.toml")
	if err := os.WriteFile(configPath, []byte(roboticus), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(firmwarePath, []byte(firmware), 0o600); err != nil {
		t.Fatal(err)
	}
	return configPath, firmwarePath
}

func loadApprovals(t *testing.T, configPath string) core.ApprovalsConfig {
	t.Helper()
	cfg, err := core.LoadConfigFromFile(configPath)
	if err != nil {
		t.Fatalf("migrated roboticus.toml does not load: %v", err)
	}
	return cfg.Approvals
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func assertFirmwareStripped(t *testing.T, firmwarePath string) {
	t.Helper()
	got := readFile(t, firmwarePath)
	if strings.Contains(got, "[approvals]") || strings.Contains(got, "spending_threshold") {
		t.Fatalf("FIRMWARE.toml still has [approvals]:\n%s", got)
	}
	if !strings.Contains(got, "be kind") {
		t.Fatalf("FIRMWARE.toml lost its rules:\n%s", got)
	}
	if msg := core.FirmwareApprovalsAdvisory(filepath.Dir(firmwarePath), "FIRMWARE.toml"); msg != "" {
		t.Fatalf("boot advisory still fires after migration: %s", msg)
	}
}

func TestFirmwareApprovalsMigration_CopiesChangedValues(t *testing.T) {
	configPath, firmwarePath := writeMigrationFixture(t,
		"[agent]\nname = \"roboticus\"\n",
		"[approvals]\nspending_threshold = 20.0\nrequire_confirmation = \"always\"\n\n"+firmwareRules)

	if err := applyFirmwareApprovalsMigration(configPath, []string{firmwarePath}); err != nil {
		t.Fatalf("migration: %v", err)
	}
	a := loadApprovals(t, configPath)
	if a.SpendThreshold != 20 || a.RequireConfirmation != core.ConfirmAlways {
		t.Fatalf("approvals = %+v, want spend_threshold 20 and require_confirmation always", a)
	}
	assertFirmwareStripped(t, firmwarePath)
}

// The defaults were written into every generated FIRMWARE.toml and never enforced. Copying them
// would turn on gates nobody chose, so they are dropped.
func TestFirmwareApprovalsMigration_DropsDefaults(t *testing.T) {
	roboticus := "[agent]\nname = \"roboticus\"\n"
	configPath, firmwarePath := writeMigrationFixture(t, roboticus,
		"[approvals]\nspending_threshold = 50.0\nrequire_confirmation = \"Risky\"\n\n"+firmwareRules)

	if err := applyFirmwareApprovalsMigration(configPath, []string{firmwarePath}); err != nil {
		t.Fatalf("migration: %v", err)
	}
	if got := readFile(t, configPath); got != roboticus {
		t.Fatalf("roboticus.toml changed for default values:\n%s", got)
	}
	assertFirmwareStripped(t, firmwarePath)
}

// A value already in roboticus.toml is the operator's current choice and wins over the old file.
func TestFirmwareApprovalsMigration_KeepsKoposValues(t *testing.T) {
	configPath, firmwarePath := writeMigrationFixture(t,
		"[approvals]\nenabled = true\nspend_threshold = 5.0\n",
		"[approvals]\nspending_threshold = 20.0\nrequire_confirmation = \"caution\"\n\n"+firmwareRules)

	if err := applyFirmwareApprovalsMigration(configPath, []string{firmwarePath}); err != nil {
		t.Fatalf("migration: %v", err)
	}
	a := loadApprovals(t, configPath)
	if a.SpendThreshold != 5 || a.RequireConfirmation != core.ConfirmCaution || !a.Enabled {
		t.Fatalf("approvals = %+v, want spend_threshold 5 kept, caution copied, enabled kept", a)
	}
	assertFirmwareStripped(t, firmwarePath)
}

// A value that is not a level cannot be copied and must not vanish in silence. The migration
// changes nothing and returns an error, so roboticus update prints MIGRATION SKIPPED and the boot
// advisory keeps naming the table.
func TestFirmwareApprovalsMigration_RefusesUnknownLevel(t *testing.T) {
	roboticus := "[agent]\nname = \"roboticus\"\n"
	firmware := "[approvals]\nrequire_confirmation = \"sometimes\"\n\n" + firmwareRules
	configPath, firmwarePath := writeMigrationFixture(t, roboticus, firmware)

	err := applyFirmwareApprovalsMigration(configPath, []string{firmwarePath})
	if err == nil || !strings.Contains(err.Error(), "sometimes") {
		t.Fatalf("err = %v, want an error naming the value", err)
	}
	if readFile(t, configPath) != roboticus || readFile(t, firmwarePath) != firmware {
		t.Fatal("a refused migration changed a file")
	}
}

func TestFirmwareApprovalsMigration_NoTableNoChange(t *testing.T) {
	roboticus := "[agent]\nname = \"roboticus\"\n"
	configPath, firmwarePath := writeMigrationFixture(t, roboticus, firmwareRules)
	missing := filepath.Join(t.TempDir(), "FIRMWARE.toml")

	if err := applyFirmwareApprovalsMigration(configPath, []string{firmwarePath, missing}); err != nil {
		t.Fatalf("migration: %v", err)
	}
	if readFile(t, configPath) != roboticus || readFile(t, firmwarePath) != firmwareRules {
		t.Fatal("migration changed files that had no [approvals] table")
	}
}
