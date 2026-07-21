// Code organization: test file split by responsibility (~500-line cap).
package browser

import (
	"context"
	"testing"
)

// --- Execute with not-running browser returns error for all action kinds ---

func TestExecute_NotRunning_AllActions(t *testing.T) {
	// Autonomous mode so the code-enforced shadow actuation gate does not intercept click/type/etc.
	// before the not-running check — this test is about not-running behavior, not the mode gate.
	b := NewBrowser(BrowserConfig{Mode: "autonomous"})
	actions := []BrowserAction{
		{Kind: ActionNavigate, URL: "https://example.com"},
		{Kind: ActionClick, Selector: "#btn"},
		{Kind: ActionType, Selector: "#input", Text: "hello"},
		{Kind: ActionScreenshot},
		{Kind: ActionPDF},
		{Kind: ActionEvaluate, Script: "1+1"},
		{Kind: ActionGetCookies},
		{Kind: ActionClearCookies},
		{Kind: ActionReadPage},
		{Kind: ActionGoBack},
		{Kind: ActionGoForward},
		{Kind: ActionReload},
	}
	for _, a := range actions {
		result := b.Execute(context.Background(), &a)
		if result.Success {
			t.Errorf("action %q should fail when browser not running", a.Kind)
		}
		if result.Error != "browser not running" {
			t.Errorf("action %q: error = %q, want %q", a.Kind, result.Error, "browser not running")
		}
		if result.Action != a.Kind {
			t.Errorf("action kind = %q, want %q", result.Action, a.Kind)
		}
	}
}

// --- executeAction with nil session ---

func TestExecuteAction_NilSession_Navigate(t *testing.T) {
	b := &Browser{cfg: BrowserConfig{CDPPort: 9222}, running: true}
	r := b.executeAction(context.Background(), &BrowserAction{Kind: ActionNavigate, URL: "http://example.com"})
	if r.Success || r.Error != "no CDP session" {
		t.Errorf("navigate with nil session: success=%v, error=%q", r.Success, r.Error)
	}
}

func TestExecuteAction_NilSession_Evaluate(t *testing.T) {
	b := &Browser{cfg: BrowserConfig{CDPPort: 9222}, running: true}
	r := b.executeAction(context.Background(), &BrowserAction{Kind: ActionEvaluate, Script: "1+1"})
	if r.Success || r.Error != "no CDP session" {
		t.Errorf("evaluate with nil session: success=%v, error=%q", r.Success, r.Error)
	}
}

func TestExecuteAction_NilSession_Screenshot(t *testing.T) {
	b := &Browser{cfg: BrowserConfig{CDPPort: 9222}, running: true}
	r := b.executeAction(context.Background(), &BrowserAction{Kind: ActionScreenshot})
	if r.Success || r.Error != "no CDP session" {
		t.Errorf("screenshot with nil session: success=%v, error=%q", r.Success, r.Error)
	}
}

func TestExecuteAction_NilSession_ReadPage(t *testing.T) {
	b := &Browser{cfg: BrowserConfig{CDPPort: 9222}, running: true}
	r := b.executeAction(context.Background(), &BrowserAction{Kind: ActionReadPage})
	if r.Success || r.Error != "no CDP session" {
		t.Errorf("read_page with nil session: success=%v, error=%q", r.Success, r.Error)
	}
}

func TestExecuteAction_NilSession_GetCookies(t *testing.T) {
	b := &Browser{cfg: BrowserConfig{CDPPort: 9222}, running: true}
	r := b.executeAction(context.Background(), &BrowserAction{Kind: ActionGetCookies})
	if r.Success || r.Error != "no CDP session" {
		t.Errorf("get_cookies with nil session: success=%v, error=%q", r.Success, r.Error)
	}
}

func TestExecuteAction_NilSession_SimpleCommands(t *testing.T) {
	b := &Browser{cfg: BrowserConfig{CDPPort: 9222}, running: true}
	for _, kind := range []ActionKind{ActionGoBack, ActionGoForward, ActionReload, ActionClearCookies} {
		r := b.executeAction(context.Background(), &BrowserAction{Kind: kind})
		if r.Success || r.Error != "no CDP session" {
			t.Errorf("%s with nil session: success=%v, error=%q", kind, r.Success, r.Error)
		}
	}
}

func TestExecuteAction_NilSession_Click(t *testing.T) {
	// Click dispatches to cdpEvaluate, which checks for nil session.
	b := &Browser{cfg: BrowserConfig{CDPPort: 9222}, running: true}
	r := b.executeAction(context.Background(), &BrowserAction{Kind: ActionClick, Selector: "#btn"})
	if r.Success || r.Error != "no CDP session" {
		t.Errorf("click with nil session: success=%v, error=%q", r.Success, r.Error)
	}
}

func TestExecuteAction_NilSession_Type(t *testing.T) {
	// Type also dispatches to cdpEvaluate.
	b := &Browser{cfg: BrowserConfig{CDPPort: 9222}, running: true}
	r := b.executeAction(context.Background(), &BrowserAction{Kind: ActionType, Selector: "#input", Text: "hello"})
	if r.Success || r.Error != "no CDP session" {
		t.Errorf("type with nil session: success=%v, error=%q", r.Success, r.Error)
	}
}

func TestExecuteAction_UnknownAction(t *testing.T) {
	b := &Browser{cfg: BrowserConfig{CDPPort: 9222}, running: true}
	r := b.executeAction(context.Background(), &BrowserAction{Kind: ActionKind("nonexistent")})
	if r.Success {
		t.Error("unknown action should not succeed")
	}
	if r.Error != "unknown action" {
		t.Errorf("error = %q, want %q", r.Error, "unknown action")
	}
}
