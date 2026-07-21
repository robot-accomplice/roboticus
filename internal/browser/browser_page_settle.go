// Code organization: part of package browser, split from browser_cdp_commands.go (~500-line cap).
package browser

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Page-settle bounds. A read must not fire at a DOM that has not rendered yet, and it must not
// hang forever on a page that never settles.
const (
	// pageSettlePoll is how often the settle probe samples the DOM. Short enough that a fast page
	// costs one or two samples, long enough not to spin.
	pageSettlePoll = 250 * time.Millisecond
	// pageSettleStableSamples is how many CONSECUTIVE identical samples mean "rendered". Two is
	// the minimum that distinguishes a settled DOM from one caught mid-render: a single sample
	// cannot tell "finished" from "paused between mutations".
	pageSettleStableSamples = 2
)

// pageSettleJS reports whether the document has finished loading and how much is actually on it.
// Element count AND text length are both sampled: a page can be text-light but control-rich (a
// search form) or text-heavy with few controls (an article), and either is legitimately "rendered".
const pageSettleJS = `(function(){
  var body=document.body;
  return JSON.stringify({
    ready: document.readyState,
    len: body ? body.innerText.trim().length : 0,
    els: document.querySelectorAll('a[href],button,input,select,textarea,[role=button],[role=link]').length
  });
})()`

type pageSample struct {
	Ready string `json:"ready"`
	Len   int    `json:"len"`
	Els   int    `json:"els"`
}

// rendered reports whether a sample shows a page worth reading: loading is done AND something is
// actually there. readyState alone is not enough -- that is the whole SPA problem. A JS-rendered
// site reaches readyState=complete with an EMPTY body and hydrates afterwards, so a read gated on
// readyState returns the shell: title present, text "", elements []. That is exactly what the
// example-target.test functional-gate run recorded.
func (s pageSample) rendered() bool {
	return s.Ready == "complete" && (s.Len > 0 || s.Els > 0)
}

// waitForPageSettled blocks until the page has rendered and stopped changing, or the budget runs
// out. It is deliberately BEST-EFFORT: on timeout the caller reads whatever is there rather than
// failing, because a page that never settles (a live ticker, a poll loop) is still readable, and
// refusing to read it would be worse than reading it late.
//
// WHY this exists: Page.navigate resolves when navigation STARTS, so read_page evaluated against a
// DOM that had not rendered. The agent asked for a page and got a shell -- and then had nothing to
// act on, which ends the run at the first step. The framework promised a page; it must deliver one.
func (b *Browser) waitForPageSettled(ctx context.Context) {
	deadline := time.Now().Add(b.pageSettleBudget())
	var last pageSample
	stable := 0

	for time.Now().Before(deadline) {
		s, ok := b.samplePage(ctx)
		if !ok {
			return // the browser cannot answer at all (no session): polling cannot help
		}
		if s.rendered() && s == last {
			if stable++; stable >= pageSettleStableSamples-1 {
				return
			}
		} else {
			stable = 0
		}
		last = s

		select {
		case <-ctx.Done():
			return
		case <-time.After(pageSettlePoll):
		}
	}
}

// samplePage runs the settle probe once. ok=false means the page could not be probed at all.
//
// The probe returns a JSON STRING (not an object) so the CDP envelope is a plain
// {result:{value:"..."}} regardless of Chrome's object serialization, matching how
// recordFromReadResult unwraps read_page.
// settleProbeFatal reports whether a failed settle probe can never recover by polling again.
//
// Only a browser that cannot answer at all qualifies. Everything else -- above all the navigate/
// evaluate race, where Page.navigate destroys the execution context and an in-flight Runtime.evaluate
// dies with it -- is TRANSIENT and resolves on the next poll. That race fires exactly when we are most
// likely to be polling, and treating it as fatal is what let 11 of 112 recorded reads return an
// unhydrated shell ({title, text:"", elements:[]}) as success, in 14ms against a >=30s budget.
func settleProbeFatal(res ActionResult) bool {
	return strings.Contains(res.Error, "no CDP session")
}

func (b *Browser) samplePage(ctx context.Context) (pageSample, bool) {
	res := b.cdpEvaluate(ctx, pageSettleJS)
	if !res.Success {
		if settleProbeFatal(res) {
			return pageSample{}, false
		}
		// Transient (context destroyed mid-navigation): report an unrendered sample so the loop keeps
		// polling to its deadline rather than abandoning the wait and reading a shell.
		return pageSample{}, true
	}
	var env struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(res.Data, &env); err != nil {
		return pageSample{}, false
	}
	var s pageSample
	if err := json.Unmarshal([]byte(strings.TrimSpace(env.Result.Value)), &s); err != nil {
		return pageSample{}, false
	}
	return s, true
}

// pageSettleBudget bounds the wait using the operator's configured browser timeout, so a slow site
// on a slow host is the operator's dial rather than a constant baked in here.
func (b *Browser) pageSettleBudget() time.Duration {
	secs := b.cfg.TimeoutSeconds
	if secs <= 0 {
		secs = DefaultTimeoutSeconds
	}
	return time.Duration(secs) * time.Second
}
