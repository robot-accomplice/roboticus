package browser

import (
	"strings"
	"testing"
)

func TestIsSchemeAllowed(t *testing.T) {
	tests := []struct {
		url     string
		allowed bool
	}{
		{"https://example.com", true},
		{"http://localhost:8080", true},
		{"file:///etc/passwd", false},
		{"FILE:///etc/passwd", false},
		{"javascript:alert(1)", false},
		{"JAVASCRIPT:void(0)", false},
		{"data:text/html,hello", false},
		{"ftp://files.example.com", false},
		{"chrome://settings", false},
		{"chrome-extension://abc/popup.html", false},
		{"about:blank", false},
		{"blob:http://example.com/uuid", false},
		{"", true}, // empty is allowed (will fail elsewhere)
		{"ws://localhost", true},
		{"wss://localhost", true},
	}

	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			got := isSchemeAllowed(tt.url)
			if got != tt.allowed {
				t.Errorf("isSchemeAllowed(%q) = %v, want %v", tt.url, got, tt.allowed)
			}
		})
	}
}

func TestValidateSelector(t *testing.T) {
	// Valid selector.
	if err := validateSelector("div.class > span#id"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Too long.
	long := strings.Repeat("a", MaxSelectorLength+1)
	if err := validateSelector(long); err == nil {
		t.Fatal("expected error for long selector")
	}

	// Contains curly braces.
	if err := validateSelector("div { color: red }"); err == nil {
		t.Fatal("expected error for curly braces")
	}

	// Exactly at limit.
	exact := strings.Repeat("x", MaxSelectorLength)
	if err := validateSelector(exact); err != nil {
		t.Fatalf("unexpected error at exact limit: %v", err)
	}
}

func TestValidateExpression(t *testing.T) {
	// Valid expression.
	if err := validateExpression("document.title"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Too long.
	long := strings.Repeat("x", MaxExpressionLength+1)
	if err := validateExpression(long); err == nil {
		t.Fatal("expected error for long expression")
	}

	// Exactly at limit.
	exact := strings.Repeat("x", MaxExpressionLength)
	if err := validateExpression(exact); err != nil {
		t.Fatalf("unexpected error at exact limit: %v", err)
	}
}

// TestValidateAction proves Execute's per-action input gate routes each action kind to
// the right guard (scheme for navigate, selector for click/type, expression for
// evaluate) and fails closed on nil — so no backend receives unvalidated input.
func TestValidateAction(t *testing.T) {
	cases := []struct {
		name    string
		action  *BrowserAction
		wantErr bool
	}{
		{"navigate-ok", &BrowserAction{Kind: ActionNavigate, URL: "https://example.com"}, false},
		{"navigate-file-blocked", &BrowserAction{Kind: ActionNavigate, URL: "file:///etc/passwd"}, true},
		{"navigate-javascript-blocked", &BrowserAction{Kind: ActionNavigate, URL: "javascript:alert(1)"}, true},
		{"click-ok", &BrowserAction{Kind: ActionClick, Selector: "#submit"}, false},
		{"click-brace-injection", &BrowserAction{Kind: ActionClick, Selector: "a{alert(1)}"}, true},
		{"type-ok", &BrowserAction{Kind: ActionType, Selector: "input[name=q]", Text: "hi"}, false},
		{"type-brace-injection", &BrowserAction{Kind: ActionType, Selector: "in{}put", Text: "x"}, true},
		{"evaluate-ok", &BrowserAction{Kind: ActionEvaluate, Script: "document.title"}, false},
		{"evaluate-too-long", &BrowserAction{Kind: ActionEvaluate, Script: strings.Repeat("x", MaxExpressionLength+1)}, true},
		{"screenshot-no-input-ok", &BrowserAction{Kind: ActionScreenshot}, false},
		{"nil-fails-closed", nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateAction(tc.action)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateAction = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

// browser_evaluate must READ page state, never act on it. Actuating through raw JS
// bypasses the machinery that makes an action land -- trusted mouse events (a JS
// .click() is untrusted and real controls ignore it), following a click into a new
// tab, and the actuation receipt trail -- so it silently does nothing while looking
// like it worked. Reads must keep working, or the tool is useless for inspection.
func TestValidateExpressionRefusesActuationButAllowsReads(t *testing.T) {
	reads := []string{
		`document.querySelectorAll('a').length`,
		`return document.querySelector('#x').value`,
		`document.title`,
		`el.value === 'expected'`,
		`document.querySelector('input').checked == true`,
		`getComputedStyle(document.body).display`,
	}
	for _, expr := range reads {
		if err := validateExpression(expr); err != nil {
			t.Errorf("read expression must be allowed, got refusal for %q: %v", expr, err)
		}
	}

	actuations := []string{
		`document.querySelector('button').click()`,
		`[...document.querySelectorAll('a')].find(x => x.textContent.includes('Apply')).click()`,
		`document.forms[0].submit()`,
		`el.dispatchEvent(new MouseEvent('click'))`,
		`document.querySelector('input').value = 'typed'`,
		`document.querySelector('#agree').checked = true`,
		`document.querySelector('select').selectedIndex = 2`,
	}
	for _, expr := range actuations {
		err := validateExpression(expr)
		if err == nil {
			t.Errorf("actuation through evaluate must be refused: %q", expr)
			continue
		}
		// The refusal has to TEACH: name the tool to use instead, or the model just
		// rephrases the same JavaScript and burns another turn.
		if !strings.Contains(err.Error(), "browser_click") {
			t.Errorf("refusal must name the correct tool, got: %v", err)
		}
	}
}

// Network mutation is the most direct irreversible action page JS can take -- one
// authenticated POST commits an order or a filing -- and it looks nothing like a DOM
// write, so the element-mutation patterns missed it entirely (v1.6.0 premortem SEC-3).
func TestValidateExpressionRefusesNetworkMutation(t *testing.T) {
	for _, expr := range []string{
		`fetch('/api/orders', {method:'POST', credentials:'include'})`,
		`new XMLHttpRequest()`,
		`navigator.sendBeacon('/track', payload)`,
		`document.forms[0].requestSubmit()`,
	} {
		if err := validateExpression(expr); err == nil {
			t.Errorf("network/form mutation must be refused: %q", expr)
		}
	}
	// Reads that merely mention a URL must still work.
	for _, expr := range []string{
		`document.querySelectorAll('a').length`,
		`location.href`,
	} {
		if err := validateExpression(expr); err != nil {
			t.Errorf("read must stay allowed, got refusal for %q: %v", expr, err)
		}
	}
}

// A cookie value is a session credential regardless of its NAME, so once document.cookie
// returns a bare string no name-keyed redaction can catch it. Blocking the read is the only
// winnable fix (v1.6.0 premortem HIGH-1: an injected page asking the agent to "check your
// cookies" would exfiltrate a live session into model context and the transcript).
func TestValidateExpressionRefusesCredentialStoreReads(t *testing.T) {
	for _, expr := range []string{
		`document.cookie`,
		`document . cookie`,
		`localStorage.getItem('token')`,
		`sessionStorage`,
		`indexedDB.databases()`,
	} {
		err := validateExpression(expr)
		if err == nil {
			t.Errorf("credential-store read must be refused: %q", expr)
			continue
		}
		if !strings.Contains(err.Error(), "browser_read_page") {
			t.Errorf("refusal should point at the safe alternative, got: %v", err)
		}
	}
	// Ordinary page reads that merely contain the substring "cookie" in prose must still work.
	if err := validateExpression(`document.body.innerText.includes('cookie banner')`); err != nil {
		t.Errorf("prose mentioning cookies must not be refused: %v", err)
	}
}
