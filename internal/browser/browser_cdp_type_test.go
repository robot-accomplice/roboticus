package browser

import (
	"strings"
	"testing"
)

// TestCdpTypeScript_SetsValueViaPrototypeSetter locks the RCA fix: browser_type must set the value
// through the native prototype setter (which React/Vue/Angular do not override on the element
// instance) and fire input AND change, so a framework-controlled input actually registers the value.
// A plain `el.value = x` reports success but the SPA ignores it (the example-target.test search submitted empty).
func TestCdpTypeScript_SetsValueViaPrototypeSetter(t *testing.T) {
	js := cdpTypeScript(&BrowserAction{Ref: "e28", Text: "Systems Engineer"})

	if !strings.Contains(js, "Object.getPrototypeOf(el)") || !strings.Contains(js, "desc.set.call(el,v)") {
		t.Fatalf("type script must set value via the native prototype setter, got:\n%s", js)
	}
	if !strings.Contains(js, "new Event('input'") || !strings.Contains(js, "new Event('change'") {
		t.Fatalf("type script must dispatch BOTH input and change so frameworks register the value:\n%s", js)
	}
	// The value is interpolated for actuation, but the script must return true (never echo the value).
	if !strings.Contains(js, "return true") {
		t.Fatalf("type script must return true, never the typed value:\n%s", js)
	}
	// Targets the read_page ref, not a guessed selector.
	if !strings.Contains(js, "data-rbt-ref") {
		t.Fatalf("type script should target the stamped ref:\n%s", js)
	}
}
