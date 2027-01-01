package configcmd

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"roboticus/internal/core"
)

// KOP-391: an operator could set the approval gates only by hand-editing roboticus.toml, and nothing
// said that gates do nothing while approvals.enabled is false. `roboticus config approvals` shows and
// sets the policy, and the setup wizard asks for the two gates a new operator most needs.

func TestApplyApprovalsFlags(t *testing.T) {
	tree := map[string]any{"approvals": map[string]any{"gated_tools": []any{"send_email"}}}
	f := approvalsFlags{
		enable: true, gate: []string{"send_email", "pay"}, block: []string{"rm"},
		timeout: 120, spendThreshold: 25, requireConfirmation: "caution",
		set: map[string]bool{"timeout": true, "spend-threshold": true, "require-confirmation": true},
	}
	if err := applyApprovalsFlags(tree, f); err != nil {
		t.Fatalf("applyApprovalsFlags: %v", err)
	}
	a := decodeApprovals(t, tree)
	if !a.Enabled || a.TimeoutSeconds != 120 || a.SpendThreshold != 25 || a.RequireConfirmation != "caution" {
		t.Fatalf("approvals = %+v", a)
	}
	// --gate adds to the list; it does not replace it or repeat an entry.
	if strings.Join(a.GatedTools, ",") != "send_email,pay" || strings.Join(a.BlockedTools, ",") != "rm" {
		t.Fatalf("gated = %v, blocked = %v", a.GatedTools, a.BlockedTools)
	}
}

// A flag the operator did not pass must not reset a value: --enable alone keeps the threshold.
func TestApplyApprovalsFlags_UnsetFlagsKeepValues(t *testing.T) {
	tree := map[string]any{"approvals": map[string]any{"spend_threshold": 40.0, "timeout_seconds": int64(60)}}
	if err := applyApprovalsFlags(tree, approvalsFlags{disable: true}); err != nil {
		t.Fatal(err)
	}
	a := decodeApprovals(t, tree)
	if a.Enabled || a.SpendThreshold != 40 || a.TimeoutSeconds != 60 {
		t.Fatalf("approvals = %+v, want spend 40 and timeout 60 kept", a)
	}
}

func TestApplyApprovalsFlags_RefusesEnableAndDisable(t *testing.T) {
	if err := applyApprovalsFlags(map[string]any{}, approvalsFlags{enable: true, disable: true}); err == nil {
		t.Fatal("accepted --enable with --disable")
	}
}

// With approvals.enabled = false a gated call runs with a warning. The operator who set gates
// must be told, or the policy reads as enforced when it is not.
func TestRenderApprovals_WarnsWhenGatesAreOff(t *testing.T) {
	var out bytes.Buffer
	if err := renderApprovals(&out, core.ApprovalsConfig{SpendThreshold: 10}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "--enable") || !strings.Contains(out.String(), "spend_threshold") {
		t.Fatalf("no warning that gates are off:\n%s", out.String())
	}

	out.Reset()
	if err := renderApprovals(&out, core.ApprovalsConfig{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "--enable") {
		t.Fatalf("warned with no gates set:\n%s", out.String())
	}
}

func TestPromptApprovals(t *testing.T) {
	got, err := promptApprovals(bufio.NewScanner(strings.NewReader("25\ncaution\n")))
	if err != nil {
		t.Fatal(err)
	}
	// The section must load as part of a real config and turn approvals on, because a gate with
	// approvals off only warns.
	cfgText := buildConfigTOML("Roboticus", "bundled", "") + got
	var cfg core.Config
	if err := toml.Unmarshal([]byte(cfgText), &cfg); err != nil {
		t.Fatalf("wizard output does not parse: %v\n%s", err, cfgText)
	}
	a := cfg.Approvals
	if !a.Enabled || a.SpendThreshold != 25 || a.RequireConfirmation != "caution" {
		t.Fatalf("approvals = %+v from:\n%s", a, got)
	}

	// Enter twice keeps the defaults and writes nothing.
	if got, err := promptApprovals(bufio.NewScanner(strings.NewReader("\n\n"))); err != nil || got != "" {
		t.Fatalf("defaults gave %q, %v; want empty", got, err)
	}
	if _, err := promptApprovals(bufio.NewScanner(strings.NewReader("0\nrisky\n"))); err == nil {
		t.Fatal("accepted an unknown level")
	}
	if _, err := promptApprovals(bufio.NewScanner(strings.NewReader("-5\n\n"))); err == nil {
		t.Fatal("accepted a negative threshold")
	}
}

func decodeApprovals(t *testing.T, tree map[string]any) core.ApprovalsConfig {
	t.Helper()
	raw, err := toml.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	var cfg core.Config
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	return cfg.Approvals
}
