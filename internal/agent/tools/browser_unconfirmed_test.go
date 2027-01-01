package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/browser"
)

// unconfirmedStubBrowser returns an Unconfirmed click result carrying a click audit, as trustedClick
// does when a mouse dispatch is delivered but its result is not confirmed before the turn ends.
type unconfirmedStubBrowser struct{}

func (b *unconfirmedStubBrowser) Start() error          { return nil }
func (b *unconfirmedStubBrowser) CurrentRefs() []string { return nil }
func (b *unconfirmedStubBrowser) CurrentURL() string    { return "https://listings.example/submit" }
func (b *unconfirmedStubBrowser) Execute(_ context.Context, a *browser.BrowserAction) browser.ActionResult {
	if a.Kind == browser.ActionScreenshot {
		return browser.ActionResult{} // no receipt in the test
	}
	data, _ := json.Marshal(map[string]any{"element": "button#apply", "label": "Submit application", "x": 640.0, "y": 300.0})
	return browser.ActionResult{
		Action: browser.ActionClick, Unconfirmed: true, Data: data,
		Error: "the click was dispatched but its result was not confirmed before the turn ended, so it MAY have taken effect; read the page to check the current state before clicking again",
	}
}

// CANCEL-1 wiring: a delivered-but-unconfirmed click must NOT be framed as a failure (that pulls a
// weak model to re-click and double-fire a submit), must surface the "may have taken effect" caveat,
// and must persist the resolved-target audit into the durable output so a possibly-real autonomous
// submission is root-causable.
func TestRunBrowserAction_UnconfirmedIsNotFailure(t *testing.T) {
	tctx := &Context{Browser: &unconfirmedStubBrowser{}, Workspace: t.TempDir()}
	res, out := runBrowserAction(context.Background(), tctx, &browser.BrowserAction{Kind: browser.ActionClick, Ref: "e5"})

	if out == nil {
		t.Fatal("unconfirmed actuation must return an early Result, not fall through to the success path")
	}
	if !res.Unconfirmed {
		t.Fatal("precondition: browser reported Unconfirmed")
	}
	if out.Outcome == OutcomeFailed {
		t.Errorf("unconfirmed click must NOT be Outcome=failed; got %v", out.Outcome)
	}
	if out.Outcome != OutcomeUnconfirmed {
		t.Errorf("unconfirmed click Outcome = %v, want OutcomeUnconfirmed", out.Outcome)
	}
	if strings.Contains(out.Output, "Browser action failed") {
		t.Errorf("unconfirmed click must not be framed as a failure: %q", out.Output)
	}
	if !strings.Contains(out.Output, "MAY have taken effect") {
		t.Errorf("unconfirmed output must carry the re-read caveat: %q", out.Output)
	}
	// RCA-1: the resolved element + coords must persist in the durable output.
	for _, want := range []string{"button#apply", "Submit application", "640,300"} {
		if !strings.Contains(out.Output, want) {
			t.Errorf("unconfirmed output missing audit fragment %q: %q", want, out.Output)
		}
	}
}
