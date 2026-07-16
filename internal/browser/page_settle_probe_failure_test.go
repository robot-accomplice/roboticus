package browser

import "testing"

// A settle probe that FAILS must not be read as "stop waiting".
//
// waitForPageSettled abandons the wait on its first unusable sample:
//
//	s, ok := b.samplePage(ctx)
//	if !ok {
//	    return // cannot probe (no session / eval failure): let the read report the real error
//	}
//
// The comment's premise is false. The read does NOT report an error: cdpReadPage evaluates readPageJS
// and returns Success with whatever is there -- for an unhydrated document that is a shell, and the
// agent is handed {title, text:"", elements:[]} labelled status=success.
//
// Recorded (roboticus.db): 11 of 112 browser_read_page calls returned exactly that shell, e.g.
//
//	{"url":"https://www.example-target.test/en/","title":"Search on example-target.test, the leading online listings portal
//	 on the Swiss market","text":"","elements":[]}   status=success   duration_ms=14
//
// 14ms, against a settle budget of >=30s. The wait cannot have run: one poll alone is 250ms, and the
// only other exit needs a stable rendered sample, impossible on the first iteration. The probe failed
// and the wait skipped itself. cdpReadPage's own comment describes this shell as the thing the wait
// exists to prevent.
//
// A probe failure is TRANSIENT and expected: Page.navigate destroys the execution context, so a
// Runtime.evaluate landing in that window fails outright -- exactly at the moment we are most likely
// to be polling. That is a reason to poll again, not to give up. Only a permanently unusable browser
// (no CDP session) can never recover, and it alone should abandon the wait.
//
// General, not site-specific: the navigate/evaluate race is CDP's, not any site's.
func TestSettleProbe_TransientEvalFailureIsNotFatal(t *testing.T) {
	// The exact shape cdpEvaluate returns when the execution context is gone mid-navigation.
	for _, transient := range []ActionResult{
		{Action: ActionEvaluate, Error: "Cannot find context with specified id"},
		{Action: ActionEvaluate, Error: "Execution context was destroyed."},
		{Action: ActionEvaluate, Error: "Inspected target navigated or closed"},
	} {
		if settleProbeFatal(transient) {
			t.Errorf("probe error %q treated as FATAL: this is the navigate/evaluate race, it resolves "+
				"on the next poll -- abandoning here is what shipped 11 shell reads as success", transient.Error)
		}
	}
}

// A browser that can never answer must still end the wait, or every read burns the whole budget.
func TestSettleProbe_NoSessionIsFatal(t *testing.T) {
	if !settleProbeFatal(ActionResult{Action: ActionEvaluate, Error: "no CDP session"}) {
		t.Error("a missing CDP session must abandon the wait: it cannot recover by polling, and " +
			"waiting out the settle budget on every read would be a pure stall")
	}
}
