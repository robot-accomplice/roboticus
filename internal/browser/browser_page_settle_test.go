package browser

import "testing"

// TestPageSample_Rendered pins the judgement that decides whether read_page fires.
//
// This is the functional-gate gate's first failure, recorded live: navigating to example-target.test returned
// {"url":"https://www.example-target.test/en/","title":"site search on example-target.test...","text":"","elements":[]}.
// Title present, body empty -- the page had reached readyState=complete and had NOT hydrated.
// The agent was handed an empty page, had nothing to act on, and the run ended at its first step.
//
// So "rendered" must mean loading is done AND something is actually there. Gating on readyState
// alone is precisely the bug: every JS-rendered site reaches complete with an empty body.
func TestPageSample_Rendered(t *testing.T) {
	tests := []struct {
		name string
		s    pageSample
		want bool
	}{
		{"the functional-gate failure: complete but unhydrated SPA shell",
			pageSample{Ready: "complete", Len: 0, Els: 0}, false},
		{"still loading",
			pageSample{Ready: "loading", Len: 500, Els: 20}, false},
		{"hydrated: text and controls",
			pageSample{Ready: "complete", Len: 4200, Els: 60}, true},
		// A search form is text-light but control-rich; an article is text-heavy with few controls.
		// Both are legitimately readable, which is why either signal suffices.
		{"control-rich, text-light (a search form)",
			pageSample{Ready: "complete", Len: 0, Els: 12}, true},
		{"text-heavy, control-light (an article)",
			pageSample{Ready: "complete", Len: 3000, Els: 0}, true},
	}
	for _, tc := range tests {
		if got := tc.s.rendered(); got != tc.want {
			t.Errorf("%s: rendered()=%v, want %v (%+v)", tc.name, got, tc.want, tc.s)
		}
	}
}

// TestPageSettleBudget_UsesTheOperatorsTimeout: a slow site on a slow host is the operator's dial,
// not a constant baked into the browser package.
func TestPageSettleBudget_UsesTheOperatorsTimeout(t *testing.T) {
	b := &Browser{cfg: BrowserConfig{TimeoutSeconds: 45}}
	if got := b.pageSettleBudget().Seconds(); got != 45 {
		t.Errorf("settle budget must follow browser.timeout_seconds: got %v", got)
	}
	// 0 = unset must not mean "never wait", which would restore the empty-read bug by default.
	b = &Browser{cfg: BrowserConfig{}}
	if got := b.pageSettleBudget().Seconds(); got != DefaultTimeoutSeconds {
		t.Errorf("an unset timeout must fall back to the default, got %v", got)
	}
}
