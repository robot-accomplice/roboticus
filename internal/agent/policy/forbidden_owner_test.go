package policy

import (
	"testing"

	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// KOP-433. The operator is never denied a tool for its risk class: a RiskForbidden tool is the
// operator's call to make. Exactly one rule owns the RiskForbidden decision for everyone else.
// The test asks every rule in the default chain on its own, so a change in rule order or
// priority cannot hide a second owner behind the first denial.
func TestForbiddenRisk_OneRuleOwnsItAndTheOperatorIsNeverDenied(t *testing.T) {
	e := NewEngine(DefaultConfig())
	reg := tools.NewRegistry()
	reg.Register(&mockToolAdapter{name: "footgun", risk: tools.RiskForbidden})

	for _, auth := range []core.AuthorityLevel{
		core.AuthorityExternal, core.AuthorityPeer, core.AuthoritySelfGenerated, core.AuthorityOperator,
	} {
		req := &ToolCallRequest{ToolName: "footgun", Arguments: `{}`, Authority: auth}
		var denied []string
		for _, r := range e.rules {
			if res := r.Evaluate(req, reg); res.Denied() {
				denied = append(denied, res.Rule)
			}
		}
		if auth == core.AuthorityOperator {
			if len(denied) != 0 {
				t.Errorf("operator was denied a forbidden tool by %v; the operator is never denied", denied)
			}
			if res := e.EvaluateWithTools(req, reg); res.Denied() {
				t.Errorf("engine denied the operator: rule=%s reason=%s", res.Rule, res.Reason)
			}
			continue
		}
		if len(denied) != 1 || denied[0] != "authority" {
			t.Errorf("authority %v: forbidden tool denied by %v, want exactly [authority]", auth, denied)
		}
	}
}
