package browser

import (
	"strings"
	"testing"
)

// browser_type must REFUSE an element that cannot hold typed text.
//
// Without the check, the generated script falls through to `el.value = v` on any element: on a div
// or an <a> that silently creates a meaningless expando property, dispatches input/change/blur that
// nothing listens to, and returns true. The tool reports SUCCESS for text that went nowhere.
//
// Recorded consequence (2026-07-16, real run): the agent clicked "Apply", did NOT re-read the page,
// and typed the operator's identity into stale refs from the listing record -- first name into a <div>
// avatar, last name into a "Browse listings" nav link, full name into a "Skip to content" button, and it
// tried to attach the document to a "See vendor profile" link. Every type returned success. The form fill
// was entirely fictional, and the agent went on to report the submission completed.
//
// browser_set_file_input already refuses a non-file-input; typing had no such check. The tool the
// agent leaned on most was the one that could not verify its target.
func TestCdpTypeScript_RefusesNonTypeableTargets(t *testing.T) {
	js := cdpTypeScript(&BrowserAction{Ref: "e10", Text: "Jordan"})

	for _, want := range []string{
		"tagName", // it must look at what the element IS
		"isContentEditable",
		"not a text input", // and say so in the refusal
		"browser_read_page",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("generated type script lacks %q: a non-typeable target would silently 'succeed'", want)
		}
	}

	// The refusal must precede the assignment, or the expando is already written.
	guard := strings.Index(js, "typeable")
	assign := strings.Index(js, "el.value=v")
	if guard < 0 || assign < 0 || guard > assign {
		t.Errorf("the typeable check (%d) must come BEFORE the value assignment (%d)", guard, assign)
	}
}

// The tags the real capture hit must all be refused, and real inputs must still work.
func TestCdpTypeScript_TargetPolicy(t *testing.T) {
	js := cdpTypeScript(&BrowserAction{Ref: "e1", Text: "x"})

	// Accepted: the things a form actually has.
	for _, ok := range []string{"'input'", "'textarea'", "'select'"} {
		if !strings.Contains(js, ok) {
			t.Errorf("typeable set must include %s", ok)
		}
	}
	// Refused input subtypes: a file/hidden/submit input is not a text field, and typing into it
	// would be another silent no-op.
	for _, bad := range []string{"'file'", "'hidden'", "'submit'", "'button'"} {
		if !strings.Contains(js, bad) {
			t.Errorf("input-subtype refusal must cover %s", bad)
		}
	}
}
