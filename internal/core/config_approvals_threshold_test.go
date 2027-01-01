package core

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// KOP-391: the spend and risk gates moved from FIRMWARE.toml, where nothing enforced them, to
// [approvals] in roboticus.toml, where ClassifyCall does.

func TestValidateApprovalRules_RefusesBadThresholdSettings(t *testing.T) {
	cases := []struct {
		name     string
		set      func(*ApprovalsConfig)
		wantPart string
	}{
		{"negative spend_threshold", func(a *ApprovalsConfig) { a.SpendThreshold = -1 }, "spend_threshold"},
		// "risky" was the FIRMWARE.toml value. It is not a level here, so it must not load
		// silently as "never".
		{"unknown require_confirmation", func(a *ApprovalsConfig) { a.RequireConfirmation = "risky" }, "require_confirmation"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{}
			tc.set(&c.Approvals)
			err := c.validateApprovalRules()
			if err == nil {
				t.Fatalf("accepted %s", tc.name)
			}
			if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), tc.wantPart) {
				t.Fatalf("error = %v, want ErrConfig naming %s", err, tc.wantPart)
			}
		})
	}
}

func TestValidateApprovalRules_AcceptsEveryConfirmationLevel(t *testing.T) {
	for _, level := range []string{"", "never", "caution", "dangerous", "always"} {
		c := &Config{}
		c.Approvals.SpendThreshold = 25.5
		c.Approvals.RequireConfirmation = level
		if err := c.validateApprovalRules(); err != nil {
			t.Errorf("require_confirmation=%q refused: %v", level, err)
		}
	}
}

// The generators must stop writing an [approvals] table that looks enforced and is not.
func TestGenerateFirmwareTOML_WritesNoApprovals(t *testing.T) {
	out := GenerateFirmwareTOML("no cold calls")
	if strings.Contains(out, "[approvals]") || strings.Contains(out, "spending_threshold") {
		t.Fatalf("FIRMWARE.toml still carries approvals:\n%s", out)
	}
}

func TestFirmwareConfig_HasNoApprovals(t *testing.T) {
	if _, ok := reflect.TypeOf(FirmwareConfig{}).FieldByName("Approvals"); ok {
		t.Fatal("FirmwareConfig.Approvals is back; the enforced settings live in roboticus.toml [approvals]")
	}
}

// An existing FIRMWARE.toml keeps its [approvals] table until roboticus update runs. Boot must say
// that the table does nothing and where the setting now lives, not ignore it in silence.
func TestFirmwareApprovalsAdvisory(t *testing.T) {
	dir := t.TempDir()
	stale := "[approvals]\nspending_threshold = 20.0\nrequire_confirmation = \"risky\"\n"
	if err := os.WriteFile(filepath.Join(dir, "FIRMWARE.toml"), []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	msg := FirmwareApprovalsAdvisory(dir, "FIRMWARE.toml")
	for _, want := range []string{"FIRMWARE.toml", "roboticus.toml", "spend_threshold", "require_confirmation"} {
		if !strings.Contains(msg, want) {
			t.Errorf("advisory %q does not name %s", msg, want)
		}
	}

	clean := filepath.Join(t.TempDir(), "FIRMWARE.toml")
	if err := os.WriteFile(clean, []byte(GenerateFirmwareTOML("")), 0o600); err != nil {
		t.Fatal(err)
	}
	if msg := FirmwareApprovalsAdvisory(filepath.Dir(clean), "FIRMWARE.toml"); msg != "" {
		t.Errorf("clean FIRMWARE.toml gave advisory %q", msg)
	}
	if msg := FirmwareApprovalsAdvisory(t.TempDir(), "FIRMWARE.toml"); msg != "" {
		t.Errorf("missing FIRMWARE.toml gave advisory %q", msg)
	}
}
