package browser

import "testing"

// A click must presume the page changed: the refs it handed out before the click are no longer
// trustworthy, so the live ref set must be emptied until the agent reads the page again.
//
// Recorded from a real run (2026-07-16): the agent read the job POSTING, clicked "Apply", and the
// site swapped the DOM in place -- an SPA route change, no Page.navigate. clearReadStamped runs ONLY
// on a hard navigation (cdpNavigate), so the posting's refs stayed in currentRefs and were still
// "live". The agent then typed the operator's identity into e10/e14/e22 from the PREVIOUS page.
//
// Every layer downstream did exactly its job and could not have caught it: enforceGroundedActuationRef
// asks whether the ref is in CurrentRefs() -- and it WAS. The set itself was the thing that lied.
//
// This is the read-first mechanism: an actuation invalidates the refs, so the next ref-targeted action
// is impossible until a re-read. Shaping, not a guard -- there is no stale-ref action to catch.
func TestClick_InvalidatesTheLiveRefSet(t *testing.T) {
	p := &navProvenance{}
	p.currentRefs = []string{"e10", "e14", "e22"}
	p.markReadStamped()

	if len(p.refs()) != 3 || !p.hasReadStamped() {
		t.Fatalf("precondition: a read should arm the ref set, got refs=%v stamped=%v",
			p.refs(), p.hasReadStamped())
	}

	// The click. No Page.navigate fires for an SPA route change.
	p.invalidateRefsOnActuation()

	if refs := p.refs(); len(refs) != 0 {
		t.Errorf("after a click the live ref set is %v, want empty: these refs point into the "+
			"pre-click DOM, and keeping them 'live' is what let identity be typed into the job "+
			"posting's chrome", refs)
	}
	if p.hasReadStamped() {
		t.Error("after a click the page must count as unread: a ref-targeted action has to force a " +
			"re-read, or the agent acts on a DOM it has never seen")
	}
}

// Parity: a read after the click re-arms the set. The mechanism must force a re-read, not wedge the
// agent out of ref-targeted actions for the rest of the session.
func TestClick_ARereadRearmsTheRefSet(t *testing.T) {
	p := &navProvenance{}
	p.currentRefs = []string{"e10"}
	p.markReadStamped()
	p.invalidateRefsOnActuation()

	p.currentRefs = []string{"e1", "e2"} // the post-click page, freshly read
	p.markReadStamped()

	if refs := p.refs(); len(refs) != 2 {
		t.Errorf("a re-read must re-arm the ref set, got %v", refs)
	}
	if !p.hasReadStamped() {
		t.Error("a re-read must re-stamp the page")
	}
}
