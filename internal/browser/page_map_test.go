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

// The text projection is READING MODE, not a page dump (KOP-80 (#313)).
//
// document.body.innerText carries nav, header, footer and sidebars -- the same chrome that made a
// read_page result ~88 elements on the recorded listing page, mostly boilerplate. The model reads this
// to ORIENT before acting, so chrome lengthens the prompt and buries the content the decision turns on.
//
// TESTING LIMIT, stated rather than implied: there is no headless browser in this suite, so these
// assert the SOURCE of the in-page script, exactly as the sibling test above does. They pin the
// properties that would be silently lost in an edit; they do not execute the DOM logic.
func TestReadTextJS_IsAReadingModeProjection(t *testing.T) {
	for want, why := range map[string]string{
		"nav":       "navigation chrome is not pruned",
		"footer":    "footer chrome is not pruned",
		"aside":     "sidebar chrome is not pruned",
		"article":   "a semantic main region is not preferred over the whole body",
		"role=main": "an ARIA main region is not recognised",
		"mode:mode": "the projection does not report which path produced it",
		"unpruned":  "there is no fallback when pruning leaves nothing",
	} {
		if !strings.Contains(readTextJS, want) {
			t.Errorf("readTextJS lacks %q: %s", want, why)
		}
	}
}

// The projection must NEVER mutate the live page, and the way it achieves that is load-bearing.
//
// A reader must not change what it reads: removing chrome from the live DOM would destroy the very
// elements the agent's refs point at. The obvious defence -- prune a cloneNode(true) -- was written
// first and is WRONG, because innerText is layout-aware and a detached clone has no layout, so it
// degrades toward textContent and pulls in hidden content. Measured on a real page: 50,038 characters
// from the cloned-and-pruned version against 33,397 for the raw body, a 50% INCREASE.
//
// So the correct implementation removes NOTHING and skips chrome subtrees while reading live nodes.
// This test pins that, because a future edit reaching for cloneNode would look like a safety
// improvement and would silently re-inflate the output.
func TestReadTextJS_RemovesNothingFromTheLivePage(t *testing.T) {
	for _, forbidden := range []string{".remove()", "removeChild", "cloneNode", "innerHTML="} {
		if strings.Contains(readTextJS, forbidden) {
			t.Errorf("readTextJS contains %q: it must neither mutate the live page nor prune a detached "+
				"clone (a clone has no layout, so innerText degrades to textContent and the projection "+
				"grows instead of shrinking)", forbidden)
		}
	}
	if !strings.Contains(readTextJS, "querySelector(CHROME)") {
		t.Error("readTextJS does not skip chrome SUBTREES; without that it either prunes destructively " +
			"or does not prune at all")
	}
}
