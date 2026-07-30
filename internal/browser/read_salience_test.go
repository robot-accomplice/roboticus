package browser

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// realPage loads a CONSTRUCTED read_page payload reproducing the structural census the ranker is
// built against: 144 elements, 93 links, 36 buttons, 2 inputs, a nameless button that IS the search
// control, duplicate names, and chrome that trips the boilerplate markers.
//
// Constructed rather than captured, on purpose. A committed capture of a live page carries whatever
// that page was showing: this fixture WAS a capture, and it held a street address, a phone number and
// named third parties, not one of which any test ever read. The ranker consumes tag, role, href, type
// and name, so the census is the fidelity that matters here. The prose never was.
func realPage(t *testing.T) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile("testdata/readpage_listing_search.json")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	var page struct {
		Elements []map[string]any `json:"elements"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatalf("fixture decode: %v", err)
	}
	if len(page.Elements) < 100 {
		t.Fatalf("fixture should be the full 144-element page, got %d", len(page.Elements))
	}
	return page.Elements
}

func rankOf(t *testing.T, scored []ScoredElement, name string) int {
	t.Helper()
	for i, s := range scored {
		if strings.EqualFold(stringField(s.Element, "name"), name) {
			return i
		}
	}
	t.Fatalf("element %q not present in the ranked output at all", name)
	return -1
}

// THE defect, on the real page: "Apply" -- the only control that advances the task -- sat at
// position 98 of 144, behind 15 "Save item" buttons and the entire footer. A weak local model had to
// reason past all of it on every web turn.
func TestSalience_ApplyRisesFromPosition98(t *testing.T) {
	els := realPage(t)

	var before int
	for i, e := range els {
		if stringField(e, "name") == "Apply" {
			before = i
		}
	}
	if before < 90 {
		t.Fatalf("fixture no longer reproduces the defect: Apply was at %d, expected ~98", before)
	}

	scored := RankBySalience(els)
	after := rankOf(t, scored, "Apply")
	if after >= 20 {
		t.Errorf("Apply ranked %d (was %d): the control that commits the task must surface in the first screenful", after, before)
	}
	t.Logf("Apply: position %d -> %d of %d", before, after, len(scored))
}

// Ranking decides ORDER, never membership. Actuation is constrained to the live ref set, so an
// element the model cannot see is one it cannot act on: dropping the wrong element does not cost
// tokens, it costs the task.
func TestSalience_RanksWithoutRemovingAnything(t *testing.T) {
	els := realPage(t)
	scored := RankBySalience(els)
	if len(scored) != len(els) {
		t.Fatalf("ranking returned %d of %d elements; it must never remove one", len(scored), len(els))
	}
	seen := make(map[string]bool, len(els))
	for _, s := range scored {
		seen[stringField(s.Element, "ref")] = true
	}
	for _, e := range els {
		if !seen[stringField(e, "ref")] {
			t.Errorf("ref %q vanished from the ranked output", stringField(e, "ref"))
		}
	}
}

// A nameless element is not a useless one. e29 on this page has an empty name and IS the search
// button -- the agent clicked it and it worked. Any "drop the nameless" rule would have hidden the
// control that starts every site search.
func TestSalience_NamelessButtonIsNotDemoted(t *testing.T) {
	els := realPage(t)
	scored := RankBySalience(els)

	var searchBtn, namelessLink = -1, -1
	for i, s := range scored {
		ref := stringField(s.Element, "ref")
		if ref == "e29" {
			searchBtn = i
		}
		if ref == "e130" { // a nameless <a> with no href: genuinely unusable
			namelessLink = i
		}
	}
	if searchBtn < 0 || namelessLink < 0 {
		t.Fatal("fixture must contain both the nameless button e29 and the nameless link e130")
	}
	if searchBtn >= namelessLink {
		t.Errorf("the nameless BUTTON (e29, the search control) ranked %d, at or below the nameless LINK at %d", searchBtn, namelessLink)
	}

	// The load-bearing claim, asserted directly on score rather than on relative position:
	// namelessness costs an INTERACTIVE control nothing. Comparing e29 only against the worst
	// elements on the page is not sensitive enough -- a demoted button still outranks a nameless
	// link and the cookie notice, so the test would pass while the search control sank out of view.
	namelessBtn := RankBySalience([]map[string]any{{"ref": "e1", "tag": "button", "name": ""}})[0].Score
	namedBtn := RankBySalience([]map[string]any{{"ref": "e1", "tag": "button", "name": "Filter"}})[0].Score
	if namelessBtn != namedBtn {
		t.Errorf("a nameless button scored %d against a named one at %d: e29 on this very page is nameless and IS the search control", namelessBtn, namedBtn)
	}
	// A nameless LINK with no destination is still demoted: that one genuinely cannot be aimed at.
	namelessA := RankBySalience([]map[string]any{{"ref": "e1", "tag": "a", "name": ""}})[0].Score
	if namelessA >= namedBtn {
		t.Errorf("a nameless, destination-less link scored %d; it cannot be described or aimed at and must be demoted", namelessA)
	}
}

// Form controls are where a task's data has to go and there is no alternative route to them, so
// they outrank everything -- including a page full of tempting links.
func TestSalience_FormControlsOutrankNavigation(t *testing.T) {
	scored := RankBySalience(realPage(t))
	titleField := rankOf(t, scored, "Title or keywords") // an <input>
	if titleField >= 10 {
		t.Errorf("the search input ranked %d; form controls must lead", titleField)
	}
}

// Boilerplate demotion must NEVER apply to a form control. A consent checkbox inside a cookie
// banner is named for the policy it accepts and is precisely the control that must be operated to
// proceed -- demoting it by its name would bury the thing blocking the task.
func TestSalience_ConsentCheckboxIsNotDemotedAsBoilerplate(t *testing.T) {
	// Compare two IDENTICAL controls differing only in whether their name trips a boilerplate
	// marker. Asserting merely that the checkbox ranks first is not sensitive enough: a form
	// control scores high enough to survive the penalty and still lead, so the test would pass
	// while the demotion silently applied.
	consent := RankBySalience([]map[string]any{
		{"ref": "e1", "tag": "input", "type": "checkbox", "name": "I accept the privacy policy"},
	})[0].Score
	plain := RankBySalience([]map[string]any{
		{"ref": "e1", "tag": "input", "type": "checkbox", "name": "I accept the terms of service"},
	})[0].Score
	neutral := RankBySalience([]map[string]any{
		{"ref": "e1", "tag": "input", "type": "checkbox", "name": "Subscribe to updates"},
	})[0].Score

	if consent != neutral || plain != neutral {
		t.Errorf("a form control was demoted for its NAME (privacy=%d, terms=%d, neutral=%d): a consent checkbox is named for the policy it accepts and is exactly the control that must be operated to proceed",
			consent, plain, neutral)
	}
	// And a boilerplate LINK by the same name is still demoted, so the rule stayed targeted.
	link := RankBySalience([]map[string]any{
		{"ref": "e1", "tag": "a", "name": "Privacy policy", "href": "/privacy"},
	})[0].Score
	if link >= neutral {
		t.Errorf("a boilerplate link scored %d, not below a form control at %d: the demotion must still apply to chrome", link, neutral)
	}
}

// A long repeated list is demoted progressively, but never below site boilerplate: the tenth
// listing still matters more than the cookie notice.
func TestSalience_RepeatedListNeverSinksBelowBoilerplate(t *testing.T) {
	scored := RankBySalience(realPage(t))
	const repeatedLabel = "Save item"
	lastRepeated, seen := -1, 0
	for i, s := range scored {
		if stringField(s.Element, "name") == repeatedLabel {
			lastRepeated = i
			seen++
		}
	}
	// FATAL, not a silent zero. This assertion was vacuous once already: the fixture's repeated
	// label was renamed and the lookup was not, so the loop matched nothing, lastRepeated stayed 0,
	// and "0 >= footer" is false -- the test passed while checking nothing. A label that no longer
	// exists in the fixture is a broken test, not a pass.
	if seen == 0 {
		t.Fatalf("no %q elements in the fixture: this test cannot assert anything, fix the label", repeatedLabel)
	}
	footer := rankOf(t, scored, "Data privacy notice")
	if lastRepeated >= footer {
		t.Errorf("the %dth repeated %q ranked %d, at or below footer boilerplate at %d",
			seen, repeatedLabel, lastRepeated, footer)
	}
}

// Equal-scored elements keep DOM order: that is the page's own reading order and the only ordering
// a reader can predict. Unstable ties would also make the prompt vary run to run.
func TestSalience_IsDeterministicAndStable(t *testing.T) {
	els := realPage(t)
	first := RankBySalience(els)
	for i := 0; i < 15; i++ {
		again := RankBySalience(els)
		for j := range first {
			if first[j].Index != again[j].Index {
				t.Fatalf("ranking is not deterministic at position %d", j)
			}
		}
	}
	// Ties preserve DOM order.
	for i := 1; i < len(first); i++ {
		if first[i-1].Score == first[i].Score && first[i-1].Index > first[i].Index {
			t.Errorf("tie at score %d reordered DOM positions %d before %d", first[i].Score, first[i-1].Index, first[i].Index)
		}
	}
}
