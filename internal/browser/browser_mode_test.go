// Code organization: test file split by responsibility (~500-line cap).
package browser

import (
	"context"
	"strings"
	"testing"
)

func TestNormalizeMode_FailClosed(t *testing.T) {
	// Empty / unknown / misconfigured MUST fail-closed to shadow (never autonomous).
	for _, raw := range []string{"", "bogus", "SHADOW", " shadow ", "Autonomouss"} {
		if got := NormalizeMode(raw); got != ModeShadow {
			t.Fatalf("NormalizeMode(%q) = %q, want shadow (fail-closed)", raw, got)
		}
	}
	if NormalizeMode("assisted") != ModeAssisted {
		t.Fatal("assisted must resolve to ModeAssisted")
	}
	if NormalizeMode(" AUTONOMOUS ") != ModeAutonomous {
		t.Fatal("autonomous must resolve to ModeAutonomous (case/space-insensitive)")
	}
}

func TestIsActuationKind(t *testing.T) {
	for _, k := range []ActionKind{ActionClick, ActionType, ActionSetFileInput, ActionEvaluate, ActionClearCookies} {
		if !isActuationKind(k) {
			t.Fatalf("%s must be classed actuation (refused in shadow)", k)
		}
	}
	for _, k := range []ActionKind{ActionNavigate, ActionReadPage, ActionScreenshot, ActionGetCookies, ActionGoBack, ActionGoForward, ActionReload} {
		if isActuationKind(k) {
			t.Fatalf("%s must NOT be classed actuation (allowed in shadow)", k)
		}
	}
}

// TestExecute_ShadowModeRefusesActuation is the code-enforcement guarantee: at the single Execute
// chokepoint, shadow mode (and any unknown/unset mode, fail-closed) REFUSES to actuate — so a model
// slip or a prompt-injection cannot submit or file. Read/observe actions are not blocked by mode.
func TestExecute_ShadowModeRefusesActuation(t *testing.T) {
	actuation := []*BrowserAction{
		{Kind: ActionClick, Selector: "#submit"},
		{Kind: ActionType, Selector: "#name", Text: "value"},
		{Kind: ActionEvaluate, Script: "document.forms[0].submit()"},
	}
	// "" and unknown must behave as shadow (fail-closed).
	for _, mode := range []string{"shadow", "", "bogus"} {
		for _, a := range actuation {
			b := NewBrowser(BrowserConfig{Mode: mode})
			res := b.Execute(context.Background(), a)
			if res.Success || !strings.Contains(res.Error, "shadow mode") {
				t.Fatalf("mode=%q %s: want shadow-mode refusal, got success=%v err=%q", mode, a.Kind, res.Success, res.Error)
			}
		}
	}
}

// TestExecute_ModeGateAllowsReadAndNonShadowActuation proves the gate is narrow: read/observe is not
// blocked by shadow, and assisted/autonomous do not apply the shadow actuation block (they proceed
// past the mode gate and only fail later on "browser not running" in this unit context).
func TestExecute_ModeGateAllowsReadAndNonShadowActuation(t *testing.T) {
	b := NewBrowser(BrowserConfig{Mode: "shadow"})
	if res := b.Execute(context.Background(), &BrowserAction{Kind: ActionReadPage}); strings.Contains(res.Error, "shadow mode") {
		t.Fatalf("read_page must NOT be blocked by shadow mode, got %q", res.Error)
	}
	for _, mode := range []string{"assisted", "autonomous"} {
		b := NewBrowser(BrowserConfig{Mode: mode})
		res := b.Execute(context.Background(), &BrowserAction{Kind: ActionClick, Selector: "#x"})
		if strings.Contains(res.Error, "shadow mode") {
			t.Fatalf("mode=%q must not apply the shadow actuation block, got %q", mode, res.Error)
		}
	}
}
