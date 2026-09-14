package browser

import "testing"

// TestSelectorCurbRefusal is the properly-scoped fix for selector-guessing: once the agent has read
// the page (refs available), a browser_click/type that authors a raw CSS selector is refused and
// steered to a ref. Keyed on BROWSER read-state (survives SPA re-renders that wipe the in-page ref
// stamps), not the stamps. A ref-based action, or a page not yet read, is never curbed; a hard nav
// disarms it until the next read.
func TestSelectorCurbRefusal(t *testing.T) {
	b := &Browser{nav: newNavProvenance()}

	// Nothing read yet -> a selector is the agent's only lever, not curbed.
	if r := b.selectorCurbRefusal(&BrowserAction{Selector: ".search-button"}); r != nil {
		t.Errorf("selector before any read must not be curbed; got %+v", r)
	}

	// After a read that HANDED BACK REFS -> a fabricated selector is refused.
	//
	// The ref set is set explicitly because that is the fact the curb keys on. This setup used to call
	// markReadStamped() alone, which asserts "after a read, refs are available" while constructing the
	// state where a read happened and refs are NOT available -- a shell read. That is the production bug
	// this test could not see: the curb refused the selector there while grounding (which disarms on an
	// empty ref set) accepted any invented ref, leaving fabrication as the agent's only legal move.
	b.nav.markReadStamped()
	b.nav.currentRefs = []string{"e0", "e12"}
	if r := b.selectorCurbRefusal(&BrowserAction{Selector: ".search-button"}); r == nil || r.Error == "" {
		t.Error("selector after a read must be refused (curb)")
	}
	// A ref-based action after a read is fine.
	if r := b.selectorCurbRefusal(&BrowserAction{Ref: "e12"}); r != nil {
		t.Errorf("ref-based action must not be curbed; got %+v", r)
	}

	// A hard navigation disarms the curb (new page, prior refs gone) until the next read.
	b.nav.clearReadStamped()
	if r := b.selectorCurbRefusal(&BrowserAction{Selector: ".search-button"}); r != nil {
		t.Errorf("selector after a nav (before re-read) must not be curbed; got %+v", r)
	}
}
