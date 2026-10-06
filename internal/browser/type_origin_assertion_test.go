package browser

import (
	"strings"
	"testing"
)

// The credential origin gate cannot be enforced from Go alone. Browser.CurrentURL is a
// CACHED value written only by agent-initiated navigation (cdpNavigate,
// recordFromReadResult, attachToTarget), and this tree subscribes to NO CDP navigation
// event -- a grep for frameNavigated / navigatedWithinDocument / Page.lifecycleEvent /
// frameStartedLoading returns nothing. So a page that moves itself (a 302 after a form
// post, a meta refresh, location.href, an SSO handoff, a compromised third-party script)
// leaves that cache naming the previous page indefinitely.
//
// A gate denominated in the cache therefore validates the OLD origin while the value lands
// on the NEW one -- and because element refs are the deterministic, unauthenticated
// sequence e0..e149, any document can ship <input data-rbt-ref="e7"> to receive it.
//
// The assertion must therefore run IN THE PAGE, in the same evaluation as the write, where
// no navigation can occur between the check and the assignment.
func TestTypeScriptAssertsOriginInPageBeforeWriting(t *testing.T) {
	script := cdpTypeScript(&BrowserAction{
		Kind: ActionType, Ref: "e7", Text: "p@ss1",
		ExpectOrigin: "https://portal.example",
	})

	if !strings.Contains(script, "location.origin") {
		t.Fatal("the injected script does not consult the document's own location.origin; a cached Go-side URL cannot close the redirect window")
	}
	if !strings.Contains(script, "https://portal.example") {
		t.Fatal("the injected script does not carry the expected origin")
	}
	// The guard must precede the element lookup and the assignment, or a navigation
	// between them reopens the window this closes.
	if strings.Index(script, "location.origin") > strings.Index(script, "var el=") {
		t.Fatal("the origin assertion runs AFTER the element is resolved; it must gate the write")
	}
	if !strings.Contains(script, "REFUSED") {
		t.Fatal("an origin mismatch must throw, not fall through to the write")
	}
}

// An ordinary text fill carries no binding and must be unaffected, or the guard would have
// been bought by breaking every non-credential type action.
func TestOrdinaryTypeIsUnaffectedByTheOriginAssertion(t *testing.T) {
	script := cdpTypeScript(&BrowserAction{Kind: ActionType, Ref: "e7", Text: "hello"})
	if strings.Contains(script, "location.origin") {
		t.Fatal("a type action with no ExpectOrigin must not carry an origin assertion")
	}
}
