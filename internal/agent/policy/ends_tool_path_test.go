package policy

import "testing"

// A denial that judges the sender or the tool itself gives the same answer to every retry, so the
// loop must stop asking the model (KOP-394). A denial that judges the arguments can be fixed by a
// corrected call, so the model must keep its chance to correct them.
func TestDecisionResult_EndsToolPathOnlyWhenNoRetryCanSucceed(t *testing.T) {
	cases := map[string]bool{
		"operator_only":               true,
		"authority":                   true,
		"command_safety":              true,
		"role_tool_policy":            true,
		RuleFailClosedNoPolicyEngine:  true,
		"path_protection":             false,
		"validation":                  false,
		"financial":                   false,
		"config_protection":           false,
		"rate_limit":                  false,
		"some_future_rule_not_listed": false,
	}
	for rule, want := range cases {
		if got := Deny(rule, "r").EndsToolPath(); got != want {
			t.Errorf("Deny(%q).EndsToolPath() = %v, want %v", rule, got, want)
		}
	}
	if Allow().EndsToolPath() {
		t.Error("an allowed call never ends the tool path")
	}
}
