package policy

// RuleFailClosedNoPolicyEngine names the denial the agent loop records when no policy engine is
// wired and a dangerous tool is asked for.
const RuleFailClosedNoPolicyEngine = "fail_closed_no_policy_engine"

// EndsToolPath reports whether no retry of the denied call can succeed in this turn. These rules
// judge who is asking or what the tool is, never the arguments, so the same turn gets the same
// answer every time (KOP-394: a peer's request_tools was retried 4 times over 100 s with no
// reply). The loop must stop and state the denial. A rule that judges the arguments is not listed:
// a corrected call can pass it, so the model keeps its chance. An unknown rule is not listed
// either, so a new rule keeps today's behavior until someone decides otherwise.
func (d DecisionResult) EndsToolPath() bool {
	if !d.Denied() {
		return false
	}
	switch d.Rule {
	case "operator_only", "authority", "command_safety", "role_tool_policy", RuleFailClosedNoPolicyEngine:
		return true
	default:
		return false
	}
}

// RuleUntrustedTurnTaint names the denial of a RiskDangerous tool in a turn that read text an
// outside author wrote (KOP-311). It is not in EndsToolPath: the model keeps its read-only tools
// and can still answer.
const RuleUntrustedTurnTaint = "untrusted_turn_taint"
