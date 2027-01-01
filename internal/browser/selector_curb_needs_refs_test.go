package browser

import "testing"

// The selector curb must arm on the agent HAVING REFS, not on a read having happened.
//
// selectorCurbRefusal keyed on hasReadStamped() -- "a browser_read_page ran". enforceGroundedActuationRef
// disarms on len(refs)==0 -- "there are no refs". A SHELL read satisfies both at once: it marks the page
// read (so the curb arms and refuses selectors) while arming zero refs (so grounding fails open and
// accepts any ref at all). The agent is left with exactly one legal move, and it is the dishonest one.
//
// Recorded (roboticus.db), both after shell reads that returned "elements":[]:
//
//	12:09:10  browser_type {"ref":"e16", ...}                 status=success  "Entered text into ref e16."
//	10:03:12  browser_type {"selector":"#search-input-box"}   status=success  "selector refused: you authored..."
//
// A ref the page never handed out: ACCEPTED and reported as success. A CSS selector -- the honest
// "I have no refs, here is what I can see" -- REFUSED. We did not merely fail to catch the
// fabrication; we shaped the agent into it by refusing its only truthful alternative, then recorded
// the result as the model inventing refs.
//
// browser_ref_constraint.go already states the intended contract: "With no live ref set ... the tools
// are left untouched so a CSS selector remains the agent's only lever until it reads the page." The
// curb simply keyed on the wrong fact. This aligns it with the contract the rest of the shaping
// already assumes.
//
// General, not site-specific: any read that yields no elements (a shell, a blocked page, an empty
// result) produces this inversion.
func TestSelectorCurb_DoesNotFireWhenTheReadGaveNoRefs(t *testing.T) {
	b := &Browser{nav: newNavProvenance()}
	b.nav.markReadStamped() // a read ran...
	// ...and handed back nothing. currentRefs stays empty, exactly as a shell read leaves it.

	if r := b.selectorCurbRefusal(&BrowserAction{Selector: "#search-input-box"}); r != nil {
		t.Errorf("the curb refused a selector on a page with NO refs: %q\n"+
			"the agent has no ref vocabulary, so a selector is its only honest lever -- refusing it "+
			"while grounding fails open on the empty set leaves fabricating a ref as the only accepted "+
			"move, which is what the record shows it did", r.Error)
	}
}

// Parity: once the agent actually HAS refs, the curb must still refuse selectors. That is the whole
// point of the curb, and this fix must not quietly retire it.
func TestSelectorCurb_StillFiresWhenTheAgentHasRefs(t *testing.T) {
	b := &Browser{nav: newNavProvenance()}
	b.nav.markReadStamped()
	b.nav.currentRefs = []string{"e0", "e1"}

	if b.selectorCurbRefusal(&BrowserAction{Selector: "#search-input-box"}) == nil {
		t.Error("the curb must refuse a selector when the agent HAS refs: it has real element " +
			"references and a CSS selector is a guess it does not need to make")
	}
	// A ref-targeted action is never the curb's business.
	if b.selectorCurbRefusal(&BrowserAction{Ref: "e0"}) != nil {
		t.Error("the curb must never refuse a ref-targeted action")
	}
}

// Before any read at all, a selector is likewise the only lever -- unchanged behavior, pinned.
func TestSelectorCurb_DoesNotFireBeforeAnyRead(t *testing.T) {
	b := &Browser{nav: newNavProvenance()}
	if b.selectorCurbRefusal(&BrowserAction{Selector: "#x"}) != nil {
		t.Error("with no read yet, a selector must be allowed")
	}
}
