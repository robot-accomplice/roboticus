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
	// "assisted" fails closed to shadow: its approval gate was never built, so it must not
	// actuate. See TestAssistedModeIsNotActuating.
	if NormalizeMode("assisted") != ModeShadow {
		t.Fatal("assisted must fail closed to shadow (its approval gate is unbuilt)")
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
// blocked by shadow, and autonomous does not apply the shadow actuation block (it proceeds
// past the mode gate and only fail later on "browser not running" in this unit context).
func TestExecute_ModeGateAllowsReadAndNonShadowActuation(t *testing.T) {
	b := NewBrowser(BrowserConfig{Mode: "shadow"})
	if res := b.Execute(context.Background(), &BrowserAction{Kind: ActionReadPage}); strings.Contains(res.Error, "shadow mode") {
		t.Fatalf("read_page must NOT be blocked by shadow mode, got %q", res.Error)
	}
	for _, mode := range []string{"autonomous"} {
		b := NewBrowser(BrowserConfig{Mode: mode})
		res := b.Execute(context.Background(), &BrowserAction{Kind: ActionClick, Selector: "#x"})
		if strings.Contains(res.Error, "shadow mode") {
			t.Fatalf("mode=%q must not apply the shadow actuation block, got %q", mode, res.Error)
		}
	}
}

// "assisted" is a named safety mode whose approval gate was never built. It MUST fail
// closed to shadow (refuse actuation), never actuate like autonomous, and it must announce
// itself so the operator's choice between shadow and autonomous is deliberate. Regression
// guard for the v1.6.0 premortem SEC-1 finding: assisted was byte-identical to autonomous.
func TestAssistedModeIsNotActuating(t *testing.T) {
	if got := NormalizeMode("assisted"); got != ModeShadow {
		t.Fatalf("assisted must resolve to shadow (its approval gate is unbuilt); got %q", got)
	}
	if got := NormalizeMode("ASSISTED "); got != ModeShadow {
		t.Fatalf("assisted normalization must be case/space-insensitive -> shadow; got %q", got)
	}
	if AssistedModeUnavailableWarning("assisted") == "" {
		t.Fatal("assisted must produce a loud startup warning")
	}
	for _, other := range []string{"shadow", "autonomous", "", "bogus"} {
		if AssistedModeUnavailableWarning(other) != "" {
			t.Errorf("only assisted should warn; %q did", other)
		}
	}
	if NormalizeMode("autonomous") != ModeAutonomous {
		t.Fatal("autonomous must still resolve to autonomous")
	}
}

// HTTP-1: the unauthenticated-loopback HTTP gate keys on IsStateChangingKind. It must cover every
// action that changes what the operator's authenticated browser is doing -- actuation, navigation,
// tab management, AND history navigation (reload re-fires the current request; back/forward move the
// real browser) -- while leaving pure observation open for local diagnostics.
func TestIsStateChangingKind(t *testing.T) {
	stateChanging := []ActionKind{
		ActionClick, ActionType, ActionSetFileInput, ActionEvaluate, ActionClearCookies,
		ActionNavigate, ActionSwitchTab, ActionCloseTab,
		ActionReload, ActionGoBack, ActionGoForward,
	}
	for _, k := range stateChanging {
		if !IsStateChangingKind(k) {
			t.Errorf("%s changes browser/page state and must be gated over unauthenticated HTTP", k)
		}
	}
	observation := []ActionKind{
		ActionReadPage, ActionScreenshot, ActionGetCookies, ActionListTabs, ActionPDF,
	}
	for _, k := range observation {
		if IsStateChangingKind(k) {
			t.Errorf("%s is pure observation and must stay open for local diagnostics", k)
		}
	}
}
