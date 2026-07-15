package browser

import (
	"strings"
	"testing"
)

// TestSelectorCurbJS is the fix for the functional-gate selector-guessing flail: a browser_click/type that authors
// a raw CSS selector while the page carries read-stamped refs is curbed in-page and steered to a ref,
// the selector-analog of the read-first URL refusal. A ref-based action (or a page with nothing read)
// is never curbed.
func TestSelectorCurbJS(t *testing.T) {
	// Selector-based action -> a guard that throws the curb error when refs are stamped.
	got := selectorCurbJS(&BrowserAction{Selector: ".search-button"})
	if !strings.Contains(got, "data-rbt-ref") || !strings.Contains(got, "throw new Error") {
		t.Errorf("selector action must emit a ref-stamped guard that throws; got %q", got)
	}
	// Ref-based action -> no curb (the agent is already using an observed ref).
	if got := selectorCurbJS(&BrowserAction{Ref: "e12"}); got != "" {
		t.Errorf("ref-based action must not be curbed; got %q", got)
	}
	// A selector alongside a ref -> ref wins, no curb.
	if got := selectorCurbJS(&BrowserAction{Ref: "e12", Selector: ".x"}); got != "" {
		t.Errorf("ref present must suppress the selector curb; got %q", got)
	}
	// No target at all -> no curb.
	if got := selectorCurbJS(&BrowserAction{}); got != "" {
		t.Errorf("no target must not be curbed; got %q", got)
	}
}
