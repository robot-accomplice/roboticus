package daemon

import (
	"testing"

	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// The policy lets a bash command use shell syntax only when the sandbox confines bash. The daemon
// must pass sandbox.confine_bash to the policy, or the exemption never applies (the 2026-12-05
// denial stays) or applies with no sandbox under it.
func TestBuildPolicy_BashShellSyntaxFollowsConfineBash(t *testing.T) {
	args := `{"command":"echo \"bytes: $(wc -c < funchal.json)\""}`
	for _, confined := range []bool{true, false} {
		cfg := core.DefaultConfig()
		cfg.Sandbox.ConfineBash = confined
		engine, _, _ := buildPolicyAndMemory(&cfg, testutil.TempStore(t))
		got := engine.Evaluate(&policy.ToolCallRequest{ToolName: "bash", Arguments: args, Authority: core.AuthorityOperator})
		if got.Denied() == confined {
			t.Errorf("confine_bash=%v: denied=%v (%s: %s)", confined, got.Denied(), got.Rule, got.Reason)
		}
	}
}
