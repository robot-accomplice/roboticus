package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

// The agent must be able to see whether a click will EXECUTE or be staged, before it plans around it.
//
// WHY THIS MATTERS: with the posture invisible, the only way to learn it was to attempt an actuation
// and read the failure. Observed on a live run: the agent planned properly, navigated, read the page,
// then discovered mid-task that every click was plan-only. The turn was spent finding out. An operator
// working around this ends up asserting the posture in the prompt by hand, which is wrong the moment
// the config changes and does not travel to the next operator (KOP-154 (#391)).
func TestBrowserActuationLabel_ReportsTheEffectivePosture(t *testing.T) {
	autonomous := core.BrowserConfig{Enabled: true, Mode: "autonomous"}
	if got := browserActuationLabel(autonomous); !strings.Contains(got, "autonomous") {
		t.Errorf("autonomous posture not reported: %q", got)
	}

	shadow := core.BrowserConfig{Enabled: true, Mode: "shadow"}
	got := browserActuationLabel(shadow)
	if !strings.Contains(got, "STAGED") {
		t.Errorf("shadow posture must say actuation is staged, not executed: %q", got)
	}
	if !strings.Contains(got, "browser.mode") {
		t.Errorf("shadow posture must name the knob that changes it, or the agent can report the block but not its remedy: %q", got)
	}
}

// The label must be derived through NormalizeMode, never read raw.
//
// An unset, typo'd or "assisted" value fail-closes to shadow. Reporting the raw string would tell the
// agent it was autonomous while every click was being staged - a false capability claim, and worse than
// silence because it would be believed. This is the same defect class as the camera advisory that
// warned about a hazard the authority floor already prevented (KOP-147 (#384)): text asserting behaviour the code
// does not have.
func TestBrowserActuationLabel_FailClosedValuesReportAsShadow(t *testing.T) {
	for _, mode := range []string{"", "assisted", "AUTONOMOUS_TYPO", "Shadow", "  "} {
		got := browserActuationLabel(core.BrowserConfig{Enabled: true, Mode: mode})
		if strings.Contains(got, "clicks, typing and uploads execute") {
			t.Errorf("mode %q fail-closes to shadow but was reported as actuating: %q", mode, got)
		}
		if !strings.Contains(got, "STAGED") {
			t.Errorf("mode %q must report as staged: %q", mode, got)
		}
	}
	// "Autonomous" differing only in case IS recognised by NormalizeMode, so it must report as such:
	// the guard above must not overreach into rejecting a legitimate value.
	if got := browserActuationLabel(core.BrowserConfig{Enabled: true, Mode: "AUTONOMOUS"}); !strings.Contains(got, "autonomous") {
		t.Errorf("case-insensitive autonomous must be recognised: %q", got)
	}
}

// With no browser configured there is no posture to report, and inventing one would be noise in every
// runtime-context call on the majority of instances.
func TestBrowserActuationLabel_EmptyWhenBrowserDisabled(t *testing.T) {
	if got := browserActuationLabel(core.BrowserConfig{Enabled: false, Mode: "autonomous"}); got != "" {
		t.Errorf("a disabled browser has no actuation posture to report, got %q", got)
	}
}
