package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

// unattendedCameraConfig is the opt-in combination the coherence warning exists to surface: a camera
// an autonomous turn can drive with no human present, because the interactive approval gate is off
// AND per-capture consent is not required.
func unattendedCameraConfig() *core.Config {
	cfg := &core.Config{}
	cfg.Approvals.Enabled = false
	cfg.Camera.Enabled = true
	cfg.Camera.RequireConsent = false
	return cfg
}

// All three opt-ins together mean an autonomous (cron/agency) turn can capture a photo with no
// approval and no per-capture consent. Each is a non-default opt-in, so the operator may want the
// combination, but they must LEARN of the exposure from their own daemon at boot rather than
// discover it in the field.
func TestWarnUnattendedCameraCapture_FiresOnTheCompoundConfig(t *testing.T) {
	out := captureLogs(t, func() { warnUnattendedCameraCapture(unattendedCameraConfig()); flushBootAdvisories() })

	for _, want := range []string{"camera", "approval", "autonomous"} {
		if !strings.Contains(strings.ToLower(out), want) {
			t.Errorf("the coherence warning must mention %q so the operator can act on it; got: %s", want, out)
		}
	}
}

// The exposure does not depend on listen at all, and the warning must not behave as if it does.
//
// This is the defect the original advisory shipped with: it required listen.enabled to fire, and told
// the operator an ambient wake phrase could take the photo. Both halves were wrong. An ambient turn is
// pinned to AuthorityExternal and the policy engine refuses a RiskDangerous tool below
// AuthoritySelfGenerated, so that capture was never possible; meanwhile the autonomous capture that IS
// possible went unwarned whenever listen was off. Turning the microphone off must not silence a hazard
// that has nothing to do with listening.
func TestWarnUnattendedCameraCapture_FiresWithListenOff(t *testing.T) {
	cfg := unattendedCameraConfig()
	cfg.Listen.Enabled = false

	out := captureLogs(t, func() { warnUnattendedCameraCapture(cfg); flushBootAdvisories() })
	if !strings.Contains(strings.ToLower(out), "camera") {
		t.Fatalf("the unattended-capture exposure is independent of listen, so the warning must still "+
			"fire with listen off, or an operator who never enables the microphone is never told; got: %s", out)
	}
}

// The warning must not claim the ambient/listen path is the hazard, because the authority floor
// refuses it. An advisory naming a hazard the code forecloses trains operators to discount every other
// boot warning, and this one sits on the camera surface where that distrust costs most.
func TestWarnUnattendedCameraCapture_DoesNotBlameTheAmbientPath(t *testing.T) {
	cfg := unattendedCameraConfig()
	cfg.Listen.Enabled = true

	out := strings.ToLower(captureLogs(t, func() { warnUnattendedCameraCapture(cfg); flushBootAdvisories() }))
	if strings.Contains(out, "ambient wake phrase can") || strings.Contains(out, "wake phrase can trigger") {
		t.Errorf("the warning must not tell the operator an ambient wake phrase can take the photo; "+
			"TestAuthorityFloor_AmbientTurnCannotInvokeDangerousTool proves the floor refuses it. got: %s", out)
	}
}

// The warning must stay silent unless ALL THREE hold. A warning that fires on a safe configuration is
// one an operator learns to ignore. Dropping any single opt-in restores a human (or consent) gate.
func TestWarnUnattendedCameraCapture_SilentUnlessAllThreeHold(t *testing.T) {
	cases := map[string]func(*core.Config){
		"approvals on":           func(c *core.Config) { c.Approvals.Enabled = true },
		"camera off":             func(c *core.Config) { c.Camera.Enabled = false },
		"consent still required": func(c *core.Config) { c.Camera.RequireConsent = true },
	}
	for name, relax := range cases {
		cfg := unattendedCameraConfig()
		relax(cfg)
		out := captureLogs(t, func() { warnUnattendedCameraCapture(cfg); flushBootAdvisories() })
		if strings.Contains(strings.ToLower(out), "camera") {
			t.Errorf("%s: a gate is restored, so the warning must be silent; got: %s", name, out)
		}
	}
}
