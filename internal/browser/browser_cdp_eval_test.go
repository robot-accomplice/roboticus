package browser

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestEvalExceptionText locks security-review finding 1: a Runtime.evaluate result carrying an
// in-page exception (bad/stale selector) yields a failure message, while a clean result does not,
// so browser_type/click cannot report fabricated success when the script actually threw.
func TestEvalExceptionText(t *testing.T) {
	if msg := evalExceptionText(json.RawMessage(`{"result":{"type":"undefined"}}`)); msg != "" {
		t.Fatalf("a clean evaluate result must report no exception, got %q", msg)
	}
	ex := json.RawMessage(`{"exceptionDetails":{"text":"Uncaught","exception":{"description":"TypeError: Cannot set properties of null (setting 'value')"}}}`)
	if msg := evalExceptionText(ex); !strings.Contains(msg, "TypeError") {
		t.Fatalf("in-page exception must surface its description, got %q", msg)
	}
}

// TestValidateRefOrSelector locks the one-of contract + the alnum ref allowlist (no selector injection).
func TestValidateRefOrSelector(t *testing.T) {
	if validateRefOrSelector(&BrowserAction{}) == nil {
		t.Fatal("neither ref nor selector must be rejected")
	}
	if validateRefOrSelector(&BrowserAction{Ref: "e1", Selector: "#x"}) == nil {
		t.Fatal("both ref and selector must be rejected")
	}
	if err := validateRefOrSelector(&BrowserAction{Ref: "e12"}); err != nil {
		t.Fatalf("valid ref rejected: %v", err)
	}
	if err := validateRefOrSelector(&BrowserAction{Selector: "#email"}); err != nil {
		t.Fatalf("valid selector rejected: %v", err)
	}
	if validateRefOrSelector(&BrowserAction{Ref: `e1"],[data-x`}) == nil {
		t.Fatal("an injection-shaped ref must be rejected (alnum/underscore only)")
	}
}

// TestElementLookupJS builds the querySelector expression for a ref vs a raw selector.
func TestElementLookupJS(t *testing.T) {
	if got := elementLookupJS(&BrowserAction{Ref: "e12"}); got != `document.querySelector('[data-rbt-ref="e12"]')` {
		t.Fatalf("ref lookup expr = %q", got)
	}
	if got := elementLookupJS(&BrowserAction{Selector: "#email"}); got != `document.querySelector("#email")` {
		t.Fatalf("selector lookup expr = %q", got)
	}
}
