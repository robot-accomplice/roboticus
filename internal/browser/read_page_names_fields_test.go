package browser

import (
	"strings"
	"testing"
)

// read_page must NAME a form field the way a person reads it: by its label.
//
// The extractor's name chain was aria-label -> name attr -> placeholder -> textContent. Every link of
// that chain misses the single most common labeling mechanism on the web:
//
//	<label for="x">Vorname</label><input id="x">
//
// aria-label is absent, the name ATTRIBUTE is absent (Angular reactive forms -- which example-filing.test is,
// per its ng-invalid/ng-touched classes -- bind with formControlName and set no name attr), there is
// no placeholder, and an <input> is a VOID element so textContent is always "". The field arrives at
// the model as name:"" -- an anonymous box.
//
// Recorded consequence (4 gate runs, 2026-07-16): the agent could not tell which input was the surname
// field because we never told it, and we recorded that as the model fabricating. Note what it DID hit:
// a <div> avatar, a "Browse listings" nav link, a "Skip to content" button -- elements that HAVE textContent
// and therefore names. It was steering by the only labels we gave it, and the real fields had none.
//
// Labels are not decoration; for a form field the label IS the field's identity.
func TestReadPage_NamesAFieldByItsLabel(t *testing.T) {
	for _, want := range []string{
		"labels",           // el.labels: the DOM's own association, <label for> and wrapping alike
		`label[for=`,       // explicit <label for="id">, for hosts where el.labels is absent
		"closest('label')", // an unassociated wrapping <label>
		"aria-labelledby",  // the author pointing at another element for the name
	} {
		if !strings.Contains(readPageJS, want) {
			t.Errorf("readPageJS has no %q: a label-only field reaches the model as name:\"\", so the "+
				"agent must guess which input is which -- and a guess is what we recorded as fabrication", want)
		}
	}
}

// autocomplete is the W3C field-identity attribute (given-name, family-name, email, tel...). Where a
// form sets it, it is a stronger signal than any label text and it is language-independent -- which
// matters on a multilingual site that may render de/fr/it. Unknown whether example-filing.test sets it (unmeasured:
// the form needs an authenticated session), so it is carried as an ADDITIONAL signal, never a required
// one, and the first real run reports what was actually there.
func TestReadPage_CarriesAutocompleteWhenPresent(t *testing.T) {
	if !strings.Contains(readPageJS, "autocomplete") {
		t.Error("readPageJS drops the autocomplete attribute: the one standardized, language-independent " +
			"statement of what a field IS")
	}
}

// The name must stay bounded and single-line: it goes into every read_page result the model sees, and
// a label with markup/whitespace would otherwise bloat the element list that already caps at 150.
func TestReadPage_KeepsFieldNamesBounded(t *testing.T) {
	if !strings.Contains(readPageJS, "slice(0,60)") {
		t.Error("the name must stay capped at 60 chars")
	}
	if !strings.Contains(readPageJS, `replace(/\s+/g,' ')`) {
		t.Error("the name must stay collapsed to a single line")
	}
}
