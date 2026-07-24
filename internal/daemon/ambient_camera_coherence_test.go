package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

// ambientCameraConfig is the exact opt-in combination the coherence warning exists to surface: an
// always-on microphone that can, with no human in the loop, trigger a physical camera capture.
func ambientCameraConfig() *core.Config {
	cfg := &core.Config{}
	cfg.Listen.Enabled = true
	cfg.Approvals.Enabled = false
	cfg.Camera.Enabled = true
	cfg.Camera.RequireConsent = false
	return cfg
}

// All four opt-ins together mean an ambient wake phrase can capture a photo with no approval and no
// per-capture consent. Each is a non-default opt-in, so the operator may want the combination, but
// they must LEARN of the exposure from their own daemon at boot rather than discover it in the field.
func TestWarnAmbientCameraCapture_FiresOnTheCompoundConfig(t *testing.T) {
	out := captureLogs(t, func() { warnAmbientCameraCapture(ambientCameraConfig()) })

	for _, want := range []string{"listen", "camera", "approval"} {
		if !strings.Contains(strings.ToLower(out), want) {
			t.Errorf("the coherence warning must mention %q so the operator can act on it; got: %s", want, out)
		}
	}
}

// The warning must stay silent unless ALL FOUR hold. A warning that fires on a safe configuration is
// one an operator learns to ignore. Dropping any single opt-in restores a human (or consent) gate.
func TestWarnAmbientCameraCapture_SilentUnlessAllFourHold(t *testing.T) {
	cases := map[string]func(*core.Config){
		"listen off":             func(c *core.Config) { c.Listen.Enabled = false },
		"approvals on":           func(c *core.Config) { c.Approvals.Enabled = true },
		"camera off":             func(c *core.Config) { c.Camera.Enabled = false },
		"consent still required": func(c *core.Config) { c.Camera.RequireConsent = true },
	}
	for name, relax := range cases {
		cfg := ambientCameraConfig()
		relax(cfg)
		out := captureLogs(t, func() { warnAmbientCameraCapture(cfg) })
		if strings.Contains(strings.ToLower(out), "camera") {
			t.Errorf("%s: a gate is restored, so the warning must be silent; got: %s", name, out)
		}
	}
}
