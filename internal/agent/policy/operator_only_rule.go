package policy

import (
	"kopos/internal/agent/tools"
)

// operatorOnlyRule denies every tool call on a turn whose sender may not instruct the EA
// (core.SecurityClaim.InstructionRefused). It runs before the authority rule and does not look at
// tool risk: on an operator-only channel a non-operator cannot start even a RiskSafe tool. It sits
// in the policy engine, so the agent loop and the skill chain both apply it, and the loop records
// each denial in the tool_calls ledger. Priority 1, listed before authorityRule, so its denial is
// the one reported; priority 0 stays free for dynamic rules (RegisterDynamic).
type operatorOnlyRule struct{}

func (r *operatorOnlyRule) Name() string  { return "operator_only" }
func (r *operatorOnlyRule) Priority() int { return 1 }

func (r *operatorOnlyRule) Evaluate(req *ToolCallRequest, _ *tools.Registry) DecisionResult {
	if req.SecurityClaim.InstructionRefused() {
		return Deny(r.Name(), "only the operator may instruct the EA on channel "+req.SecurityClaim.Channel+"; this sender's message is data, not an instruction")
	}
	return Allow()
}
