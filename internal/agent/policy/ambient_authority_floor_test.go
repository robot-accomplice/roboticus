package policy

import (
	"testing"

	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// The authority floor is what actually decides whether an ambient (listen-origin) turn can reach a
// physical-world tool, and until this test existed nothing pinned it. A boot advisory shipped in
// v1.7.0 telling operators that a compound config let an ambient wake phrase take a photo "with no
// human in the loop" -- a capture the floor had always denied. The advisory's own tests passed,
// because they asserted that the warning FIRED, never that the hazard it named was real.
//
// So this test pins the premise rather than the mechanism: whatever the advisory says, and whatever
// the four camera/approval opt-ins are set to, an External-authority turn cannot invoke a
// RiskDangerous tool. If a future change means ambient capture SHOULD be reachable, this test is the
// thing that must be changed deliberately -- which is the point.
func TestAuthorityFloor_AmbientTurnCannotInvokeDangerousTool(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	reg := tools.NewRegistry()
	reg.Register(&mockToolAdapter{name: "camera_capture", risk: tools.RiskDangerous})

	// An ambient turn: PresetListen pins AuthorityAmbient, ResolveSecurityClaim resolves it to
	// AuthorityExternal with an unraisable ceiling, and stageAuthority copies that into
	// session.Authority -- which is the value the loop hands the engine.
	// The floor is checked with no claim, so no claim-based rule (operator_only) decides first: the
	// floor must hold on its own.
	res := pe.EvaluateWithTools(&ToolCallRequest{
		ToolName:  "camera_capture",
		Arguments: `{}`,
		Authority: core.AuthorityExternal,
	}, reg)

	if !res.Denied() {
		t.Fatalf("BLOCKER: an ambient (External) turn was ALLOWED to invoke a RiskDangerous tool; "+
			"the authority floor is the only thing standing between a recorded/bystander wake phrase "+
			"and the physical world. rule=%s reason=%s", res.Rule, res.Reason)
	}
	if res.Rule != "authority" {
		t.Errorf("the denial must come from the authority floor so it holds regardless of approval "+
			"and consent configuration; got rule=%s reason=%s", res.Rule, res.Reason)
	}

	// The real ambient claim is also refused by operator_only: the room is not the operator.
	listen := &core.SecurityClaim{Channel: "listen", Authority: core.AuthorityExternal, Ceiling: core.AuthorityExternal}
	if r := pe.EvaluateWithTools(&ToolCallRequest{
		ToolName: "camera_capture", Arguments: `{}`, Authority: listen.Authority, SecurityClaim: listen,
	}, reg); !r.Denied() {
		t.Fatalf("BLOCKER: a listen-channel turn was ALLOWED to invoke a RiskDangerous tool")
	}
}

// The control for the test above. Without it, a blanket deny of camera_capture would satisfy the
// ambient assertion and the floor could rot away unnoticed: the test would still pass while proving
// nothing about authority. An operator-authority turn must still reach the tool.
func TestAuthorityFloor_OperatorTurnMayInvokeDangerousTool(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	reg := tools.NewRegistry()
	reg.Register(&mockToolAdapter{name: "camera_capture", risk: tools.RiskDangerous})

	res := pe.EvaluateWithTools(&ToolCallRequest{
		ToolName:      "camera_capture",
		Arguments:     `{}`,
		Authority:     core.AuthorityOperator,
		SecurityClaim: &core.SecurityClaim{Authority: core.AuthorityOperator},
	}, reg)

	if res.Denied() {
		t.Fatalf("an operator turn must still be able to use the camera, or the ambient assertion "+
			"above proves nothing about authority; rule=%s reason=%s", res.Rule, res.Reason)
	}
}

// The turn class the unattended-capture advisory actually describes. An autonomous (cron/agency)
// turn resolves to AuthoritySelfGenerated, which CLEARS the RiskDangerous floor -- so with approvals
// disabled and camera.require_consent=false, a capture really can happen with no human present.
// That is the exposure worth warning about, and this test is why the advisory names it.
func TestAuthorityFloor_AutonomousTurnClearsTheDangerousFloor(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	reg := tools.NewRegistry()
	reg.Register(&mockToolAdapter{name: "camera_capture", risk: tools.RiskDangerous})

	res := pe.EvaluateWithTools(&ToolCallRequest{
		ToolName:      "camera_capture",
		Arguments:     `{}`,
		Authority:     core.AuthoritySelfGenerated,
		SecurityClaim: &core.SecurityClaim{Channel: "cron", Authority: core.AuthoritySelfGenerated},
	}, reg)

	if res.Denied() {
		t.Fatalf("an autonomous turn was denied by %s (%s); if this is now the posture, the "+
			"unattended-camera boot advisory in internal/daemon describes a hazard that no longer "+
			"exists and must be corrected with it", res.Rule, res.Reason)
	}
}
