package browser

import (
	"strings"
	"testing"
)

// A ref-targeted actuation must be REFUSED once an actuation has happened without a re-read.
//
// Recorded verbatim (roboticus.db, 2026-07-16 14:30:49-14:32:02, every row status=success):
//
//	14:30:49 browser_read_page                 -> armed e0..eN on the example-target.test listing page (16.5KB)
//	14:31:03 browser_click {"ref":"e33"}       -> e33 = button "Apply"
//	14:31:16 browser_type  {"ref":"e34", ...}  -> identity.first_name   e34 = span "Price estimate"
//	14:31:29 browser_type  {"ref":"e35", ...}  -> identity.last_name    e35 = button "See my results"
//	14:31:31 browser_type  {"ref":"e36", ...}  -> identity.full_name    e36 = a "Example Vendor AG"
//	14:31:33 browser_type  {"ref":"e37", ...}  -> identity.email        e37 = a "See vendor profile"
//	14:31:45 browser_type  {"ref":"e38", ...}  -> identity.address      e38 = a "4 listings"
//	...through e41 <- identity.date_of_birth
//
// No browser_read_page occurs anywhere between the click and the types. The agent clicked "Apply",
// ASSUMED a form had appeared at the next refs, and enumerated its identity fields onto e34..e41 in
// order -- one field per consecutive ref. It never observed a form. Every element it hit was in fact a
// named, live element of the PREVIOUS page ("Price estimate from example-target.test" is not a first-name field),
// so this is not a misread: it is targeting refs whose MEANING was never observed.
//
// Nothing could refuse it. The refs WERE in the live set (that read armed them), so
// enforceGroundedActuationRef passed them; the selector curb only governs `selector`; and cdpType has
// no read-since-actuation gate. The framework then reported "Entered text into ref e34." eight times.
//
// The gate FAILS CLOSED and does not touch currentRefs. A previous attempt (reverted, cadff481)
// cleared the ref set after a click, which fails OPEN: every consumer treats an empty set as "no
// shaping" and the selector curb, the ref enum and the grounding check all disarm at once.
func TestActuation_RefusesARefTargetedActionAfterAnActuationWithoutAReread(t *testing.T) {
	p := &navProvenance{}
	p.currentRefs = []string{"e33", "e34", "e35"}
	p.markReadStamped() // 14:30:49

	if r := p.staleRefCurbRefusal(&BrowserAction{Ref: "e33"}); r != nil {
		t.Fatalf("precondition: a ref action straight after a read must be allowed, got refusal %q", r.Error)
	}

	p.markActuated() // 14:31:03, the click on e33 "Apply"

	// 14:31:16: type identity.first_name into e34, with no read in between.
	r := p.staleRefCurbRefusal(&BrowserAction{Ref: "e34"})
	if r == nil {
		t.Fatal("a ref-targeted action after an actuation with no re-read was ALLOWED: this is the " +
			"exact call that put the operator's identity into a 'Price estimate' span, and every " +
			"following field onto the next consecutive ref")
	}
	if !strings.Contains(r.Error, "browser_read_page") {
		t.Errorf("the refusal must name the way out (re-read), got: %q", r.Error)
	}

	// The refusal must NOT be achieved by emptying the ref set: that is what fails open.
	if len(p.refs()) != 3 {
		t.Errorf("the live ref set must survive the refusal (got %v): clearing it disarms the selector "+
			"curb, the ref enum and the grounding check, which is strictly worse than the stale ref", p.refs())
	}
	if !p.hasReadStamped() {
		t.Error("the read stamp must survive: the selector curb arms on it, and dropping it hands the " +
			"agent back the CSS-selector lever")
	}
}

// A re-read clears the gate: the mechanism forces a read, it does not wedge the agent.
func TestActuation_ARereadClearsTheGate(t *testing.T) {
	p := &navProvenance{}
	p.currentRefs = []string{"e1"}
	p.markReadStamped()
	p.markActuated()

	if p.staleRefCurbRefusal(&BrowserAction{Ref: "e1"}) == nil {
		t.Fatal("precondition: the gate should be closed after an actuation")
	}
	p.markReadStamped() // the agent re-reads

	if r := p.staleRefCurbRefusal(&BrowserAction{Ref: "e1"}); r != nil {
		t.Errorf("a re-read must reopen ref-targeted actuation, got refusal %q", r.Error)
	}
}

// Parity: the gate is about REFS whose meaning was never observed. A selector-targeted action is the
// selector curb's business, not this one, and must not be double-refused here.
func TestActuation_GateIgnoresSelectorTargetedActions(t *testing.T) {
	p := &navProvenance{}
	p.markReadStamped()
	p.markActuated()

	if r := p.staleRefCurbRefusal(&BrowserAction{Selector: "#search"}); r != nil {
		t.Errorf("a selector action is the selector curb's to judge, got refusal from this gate: %q", r.Error)
	}
}
