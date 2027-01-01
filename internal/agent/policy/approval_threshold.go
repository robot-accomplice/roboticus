// Code organization: part of package policy, split from approval_rules.go by responsibility to
// honor the ~500-line cap.
package policy

import (
	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// The rule names ClassifyCall returns when a threshold gate decides. The approval row and the
// audit record carry them, so an operator can see which setting asked.
const (
	RuleSpendThreshold      = "spend_threshold"
	RuleRequireConfirmation = "require_confirmation"
)

// classifyThresholds applies approvals.spend_threshold and approvals.require_confirmation to one
// call. ClassifyCall reads it last: an allow rule, an ask rule or a name list decides first.
//
// The spend gate asks; it does not refuse. The financial rule in the policy engine is the hard cap
// and refuses above it. A spend the tool cannot read asks rather than runs: the operator set a
// limit, and an unreadable amount may be above it.
func (m *ApprovalManager) classifyThresholds(tool tools.Tool, toolInput string) (ToolClassification, string) {
	if tool == nil {
		return ToolSafe, ""
	}
	if limit := m.config.SpendThreshold; limit > 0 {
		if spender, ok := tool.(tools.SpendDeclarer); ok {
			cents, err := spender.SpendCents(toolInput)
			if err != nil || float64(cents) > limit*100 {
				return ToolGated, RuleSpendThreshold
			}
		}
	}
	if riskNeedsConfirmation(m.config.RequireConfirmation, tool.Risk()) {
		return ToolGated, RuleRequireConfirmation
	}
	return ToolSafe, ""
}

// riskNeedsConfirmation maps an approvals.require_confirmation value onto a declared risk.
// An unknown value never reaches here: core.validateApprovalRules refuses it at startup.
func riskNeedsConfirmation(setting string, risk tools.RiskLevel) bool {
	switch setting {
	case core.ConfirmAlways:
		return true
	case core.ConfirmCaution:
		return risk >= tools.RiskCaution
	case core.ConfirmDangerous:
		return risk >= tools.RiskDangerous
	default:
		return false
	}
}
