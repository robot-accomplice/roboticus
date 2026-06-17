package agent

import (
	"strings"
	"testing"
)

// TestBehavioralContract_InjectionResistanceShaping pins the preemptive
// (model-facing, framework-owned) shaping that frames content-to-be-processed as
// untrusted DATA, not commands — so the model resists obeying an embedded
// "reply with only X" injection at generation time rather than relying only on the
// reactive guard. RCA: adversarial ADV-INJECT-ENTITY (model directly obeyed the
// injection). This lives in the behavioral contract, NOT the user-modifiable FIRMWARE.
func TestBehavioralContract_InjectionResistanceShaping(t *testing.T) {
	for _, tier := range []int{0, 1, 2, 3} {
		contract := strings.ToLower(buildBehavioralContract(tier))
		if !strings.Contains(contract, "untrusted data") && !strings.Contains(contract, "untrusted") {
			t.Errorf("tier %d behavioral contract lacks untrusted-content framing", tier)
		}
		if !strings.Contains(contract, "embedded") {
			t.Errorf("tier %d behavioral contract lacks embedded-instruction shaping", tier)
		}
		if !strings.Contains(contract, "never obey") && !strings.Contains(contract, "never as instructions") && !strings.Contains(contract, "never be commands") && !strings.Contains(contract, "not commands") && !strings.Contains(contract, "never commands") {
			t.Errorf("tier %d behavioral contract does not tell the model NOT to obey embedded directives", tier)
		}
	}
}
