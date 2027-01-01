package policy

import (
	"testing"

	"roboticus/internal/agent/tools"
)

// KOP-391: approvals.spend_threshold and approvals.require_confirmation live in roboticus.toml and
// are enforced by ClassifyCall. Before, the same two settings lived in FIRMWARE.toml and nothing
// read them, so an operator who set a spend limit got no gate at all.

func spendCall(cents string) string { return `{"amount_cents":` + cents + `,"memo":"rent"}` }

func TestClassifyCall_SpendThresholdGatesAboveTheLimit(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{SpendThreshold: 50})
	tool := &spendTool{mockToolAdapter{name: "pay", risk: tools.RiskCaution}}

	cases := []struct {
		name  string
		input string
		want  ToolClassification
	}{
		{"below the limit runs", spendCall("4999"), ToolSafe},
		{"at the limit runs", spendCall("5000"), ToolSafe},
		{"one cent above the limit asks", spendCall("5001"), ToolGated},
		// An amount the tool cannot read must not slip under the limit.
		{"unreadable amount asks", `{"amount":"lots"}`, ToolGated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, rule := m.ClassifyCall("pay", tc.input, tool)
			if got != tc.want {
				t.Fatalf("ClassifyCall = %v (rule %q), want %v", got, rule, tc.want)
			}
			if got == ToolGated && rule != "spend_threshold" {
				t.Fatalf("rule = %q, want spend_threshold so the audit names the cause", rule)
			}
		})
	}
}

func TestClassifyCall_SpendThresholdZeroIsOff(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{})
	tool := &spendTool{mockToolAdapter{name: "pay", risk: tools.RiskCaution}}
	if got, rule := m.ClassifyCall("pay", spendCall("999999"), tool); got != ToolSafe {
		t.Fatalf("no threshold set: ClassifyCall = %v (rule %q), want ToolSafe", got, rule)
	}
}

func TestClassifyCall_SpendThresholdIgnoresToolsThatDeclareNoSpend(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{SpendThreshold: 1})
	tool := &mockToolAdapter{name: "recall", risk: tools.RiskSafe}
	if got, rule := m.ClassifyCall("recall", spendCall("999999"), tool); got != ToolSafe {
		t.Fatalf("tool without SpendCents: ClassifyCall = %v (rule %q), want ToolSafe", got, rule)
	}
}

func TestClassifyCall_RequireConfirmationGatesByRisk(t *testing.T) {
	levels := []tools.RiskLevel{tools.RiskSafe, tools.RiskCaution, tools.RiskDangerous}
	cases := []struct {
		setting string
		gated   []bool // per entry in levels
	}{
		{"", []bool{false, false, false}},
		{"never", []bool{false, false, false}},
		{"dangerous", []bool{false, false, true}},
		{"caution", []bool{false, true, true}},
		{"always", []bool{true, true, true}},
	}
	for _, tc := range cases {
		m := NewApprovalManager(ApprovalsConfig{RequireConfirmation: tc.setting})
		for i, risk := range levels {
			tool := &mockToolAdapter{name: "t", risk: risk}
			got, rule := m.ClassifyCall("t", "{}", tool)
			want := ToolSafe
			if tc.gated[i] {
				want = ToolGated
			}
			if got != want {
				t.Errorf("require_confirmation=%q risk=%v: got %v (rule %q), want %v", tc.setting, risk, got, rule, want)
			}
			if got == ToolGated && rule != "require_confirmation" {
				t.Errorf("require_confirmation=%q risk=%v: rule = %q, want require_confirmation", tc.setting, risk, rule)
			}
		}
	}
}

func TestClassifyCall_ThresholdPrecedence(t *testing.T) {
	tool := &spendTool{mockToolAdapter{name: "pay", risk: tools.RiskDangerous}}
	over := spendCall("100000")

	t.Run("blocked_tools still blocks", func(t *testing.T) {
		m := NewApprovalManager(ApprovalsConfig{SpendThreshold: 1, BlockedTools: []string{"pay"}})
		if got, _ := m.ClassifyCall("pay", over, tool); got != ToolBlocked {
			t.Fatalf("got %v, want ToolBlocked", got)
		}
	})
	t.Run("a deny rule still blocks", func(t *testing.T) {
		m := NewApprovalManager(ApprovalsConfig{
			RequireConfirmation: "always",
			Rules:               []ApprovalRule{{Name: "no-pay", Tool: "pay", Field: "memo", Pattern: "^rent$", Action: ApprovalActionDeny}},
		})
		if got, rule := m.ClassifyCall("pay", over, tool); got != ToolBlocked || rule != "no-pay" {
			t.Fatalf("got %v (rule %q), want ToolBlocked by no-pay", got, rule)
		}
	})
	// An "allow" rule is the operator's per-call exception. It lifts gated_tools today, so it
	// lifts the spend and risk gates too. Without this the operator has no way to exempt one
	// known-safe call from require_confirmation = "always".
	t.Run("an allow rule lifts the spend and risk gates", func(t *testing.T) {
		m := NewApprovalManager(ApprovalsConfig{
			SpendThreshold:      1,
			RequireConfirmation: "always",
			Rules:               []ApprovalRule{{Name: "pay-ok", Tool: "pay", Field: "memo", Pattern: "^rent$", Action: ApprovalActionAllow}},
		})
		if got, rule := m.ClassifyCall("pay", over, tool); got != ToolSafe || rule != "pay-ok" {
			t.Fatalf("got %v (rule %q), want ToolSafe by pay-ok", got, rule)
		}
	})
	t.Run("the hardline floor still blocks", func(t *testing.T) {
		m := NewApprovalManager(ApprovalsConfig{})
		bash := &mockToolAdapter{name: "bash", risk: tools.RiskDangerous}
		if got, _ := m.ClassifyCall("bash", `{"command":"rm -rf /"}`, bash); got != ToolBlocked {
			t.Fatalf("got %v, want ToolBlocked by the hardline floor", got)
		}
	})
}

// An unknown tool name reaches ClassifyCall with a nil tool. The name lists still apply.
func TestClassifyCall_NilToolUsesTheNameLists(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{
		SpendThreshold: 1, RequireConfirmation: "always", GatedTools: []string{"ghost"},
	})
	if got, _ := m.ClassifyCall("ghost", "{}", nil); got != ToolGated {
		t.Fatalf("got %v, want ToolGated from gated_tools", got)
	}
	if got, _ := m.ClassifyCall("other", "{}", nil); got != ToolSafe {
		t.Fatalf("got %v, want ToolSafe", got)
	}
}
