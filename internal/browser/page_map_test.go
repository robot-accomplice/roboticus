package browser

import (
	"encoding/json"
	"strings"
	"testing"
)

// browser_read_page must hand the model a PROSE-LESS MAP: everything it can click on or enter text
// into, and nothing else.
//
// It used to return {url, title, text, elements}. Measured on the real recorded read (2026-07-17
// 06:45:44, example-target.test listing detail, 17,854 chars): 6,566 chars (36%) was page prose the model waded
// through before its FIRST ref -- ~1,869 tokens -- with "Apply" (e33) sitting 63% into the payload.
// The map is what the agent ACTS on; the prose is what it accumulated.
//
// Prose is not lost, it MOVES: browser_read_text answers "what does this page say" for the tasks where
// that is the job. One tool answers "what can I do here", the other "what does it say".
func TestReadPageJS_ProducesNoProse(t *testing.T) {
	if strings.Contains(readPageJS, "innerText") {
		t.Error("readPageJS still computes body innerText: the map must be prose-less, and skipping it " +
			"also skips a full layout pass on every read")
	}
	if strings.Contains(readPageJS, "text:txt") {
		t.Error("readPageJS still emits a text field")
	}
	// The map itself must survive intact -- it is the whole point.
	for _, want := range []string{"elements", "ref:ref", "url:document.URL", "title:document.title"} {
		if !strings.Contains(readPageJS, want) {
			t.Errorf("the map lost %q: it must still say where it is and what is actionable", want)
		}
	}
}

// The model must not SEE hrefs; navigation provenance must still RECORD them.
//
// hrefs are 3,358 chars -- 31% of the map -- across 87 elements, and the model cannot use them: it
// acts on refs. recordFromReadResult extracts them server-side, so observed-URL navigation is
// unaffected. Order is load-bearing: strip before recording and the read-first navigation contract
// breaks outright (every real link becomes unobserved, so browser_navigate refuses all of them).
func TestStripHrefs_ModelSeesNoHrefsButProvenanceStillRecords(t *testing.T) {
	raw := json.RawMessage(`{"result":{"type":"object","value":{"url":"https://www.example-target.test/en/listings/detail/abc","title":"SPECIALIST SAP SCM","elements":[
		{"ref":"e33","tag":"button","role":"","name":"Apply","type":"button"},
		{"ref":"e36","tag":"a","role":"","name":"Example Vendor AG","href":"https://www.example-target.test/en/companies/25640-example-company-ag/"}
	]}}}`)

	// Provenance first: the href must be recorded as observed.
	p := newNavProvenance()
	p.recordFromReadResult(raw)
	if !p.allowNavigate("https://www.example-target.test/en/companies/25640-example-company-ag/") {
		t.Fatal("provenance did not record the href: stripping must happen AFTER recording, or the " +
			"read-first navigation contract refuses every real link the agent can see")
	}

	// Then the model-facing payload: no hrefs.
	lean, ok := stripHrefsForModel(raw)
	if !ok {
		t.Fatal("stripHrefsForModel refused a well-formed read payload")
	}
	if strings.Contains(string(lean), "href") {
		t.Errorf("the model-facing map still carries hrefs: 31%% of the map, unusable by a model that "+
			"acts on refs. got: %s", string(lean))
	}
	// Everything actionable survives.
	for _, want := range []string{`"ref":"e33"`, `"name":"Apply"`, `"ref":"e36"`, `"name":"Example Vendor AG"`, "example-target.test/en/listings/detail/abc"} {
		if !strings.Contains(string(lean), want) {
			t.Errorf("the map lost %q -- it must still name everything actionable", want)
		}
	}
}

// A payload it cannot parse is one it must not mangle.
func TestStripHrefs_RefusesWhatItCannotParse(t *testing.T) {
	if _, ok := stripHrefsForModel(json.RawMessage("not json")); ok {
		t.Error("must refuse to rewrite a payload it cannot parse")
	}
}

// browser_read_text is where prose lives now.
func TestReadTextJS_ReturnsProse(t *testing.T) {
	for _, want := range []string{"innerText", "url:document.URL", "title:document.title"} {
		if !strings.Contains(readTextJS, want) {
			t.Errorf("readTextJS lacks %q: it is the tool that answers 'what does this page say'", want)
		}
	}
	if strings.Contains(readTextJS, "data-rbt-ref") {
		t.Error("readTextJS must not stamp refs: it is a reader, not the map, and stamping here would " +
			"silently re-number the live ref set out from under the agent")
	}
}
