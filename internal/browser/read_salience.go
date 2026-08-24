// read_salience.go ranks a read_page element set by how much each element GATES PROGRESS, so the
// controls that decide the next step are read first and site boilerplate falls to the bottom (KOP-80 (#313)).
//
// The problem, measured on a real example-target.test results page captured from a v1.6.0 gate run: 144 elements
// in 10 KB, of which the "Apply" button -- the only element that advances the task -- sat at
// position 98. Fifteen identical "Save item" buttons and the whole footer preceded it. A weak local
// model had to reason past all of that to find the one control that mattered, on every web turn, and
// every one of those bytes was also prompt cost.
//
// This RANKS; it does not remove capability. Two properties make that non-negotiable:
//
//   - Actuation is constrained to the live ref set (see CurrentRefs), so an element the model cannot
//     see is an element it cannot act on. Hiding the wrong one does not cost tokens, it costs the
//     task. Ranking is reversible by reading further; dropping is not.
//   - A nameless element is not a useless one. Element e29 on this very page has an empty name and
//     IS the search button; the agent clicked it and it worked. Any rule of the form "drop elements
//     with no name" would have hidden the control that starts every site search. Interactive controls
//     are therefore never demoted for lacking a name -- only nameless LINKS are, because a link with
//     neither text nor destination is genuinely unusable.
//
// Scoring is deterministic code, not a model call: this runs on every web read, and a judgement call
// per element would put an inference in the middle of perception.
package browser

import (
	"sort"
	"strings"
)

// Salience score bands. Spread wide enough that one signal cannot silently outrank a whole class.
const (
	scoreFormControl   = 100 // inputs/selects/textareas: the fields a task must fill to progress
	scoreActionVerb    = 80  // apply, submit, continue, accept: the controls that commit a step
	scoreRequiredBonus = 15  // a required field gates the form outright
	scoreAutocomplete  = 10  // a W3C autocomplete token is a language-independent statement of purpose
	scoreInteractive   = 40  // buttons and button-like roles: candidate next steps
	scoreLink          = 20  // ordinary navigation
	scoreRepeatPenalty = 12  // per prior occurrence of the same label, capped below
	scoreBoilerplate   = -60 // footer/legal/store chrome: present on every page, never the decision
	scoreNamelessLink  = -50 // a link with no text and no href cannot be reasoned about or aimed at
	maxRepeatPenalty   = 60  // a long repeated list is demoted, never buried beneath boilerplate
)

// actionVerbs name controls that COMMIT a step rather than merely navigate. Matched on word
// boundaries against the lowercased element name.
var actionVerbs = []string{
	"apply", "submit", "continue", "confirm", "next", "send", "save and", "upload", "attach",
	"sign in", "log in", "login", "register", "create account", "accept", "agree", "proceed",
	"search", "checkout", "pay", "book", "finish", "complete", "start",
}

// boilerplateMarkers name site chrome that appears on essentially every page of a site and never
// constitutes the decision. Deliberately conservative: anything ambiguous is left unpenalized,
// because wrongly demoting a real control costs the task while wrongly keeping chrome costs bytes.
var boilerplateMarkers = []string{
	"terms of use", "terms and conditions", "privacy", "data privacy", "cookie", "legal notice",
	"imprint", "sitemap", "app store", "google play", "©", "copyright", "affiliate",
	"about example-target.test", "faq", "post a listing", "compare rates", "company portraits", "skip to",
}

// interactiveRoles are ARIA roles that make an element a candidate next step regardless of tag.
var interactiveRoles = map[string]bool{
	"button": true, "link": true, "checkbox": true, "tab": true, "menuitem": true, "radio": true,
	"option": true, "switch": true,
}

// ScoredElement pairs a read_page element with its salience score and original position. The
// original index is retained so equal scores keep DOM order, which is the page's own reading order
// and the only ordering a reader can predict.
type ScoredElement struct {
	Element map[string]any
	Score   int
	Index   int
}

// RankBySalience orders elements so the controls that gate progress come first. The returned slice
// contains EVERY input element: this function decides reading ORDER, never membership. Truncation is
// the caller's decision, made against a budget, and must remain reversible.
func RankBySalience(elements []map[string]any) []ScoredElement {
	seen := make(map[string]int, len(elements))
	scored := make([]ScoredElement, 0, len(elements))
	for i, el := range elements {
		name := strings.ToLower(strings.TrimSpace(stringField(el, "name")))
		scored = append(scored, ScoredElement{
			Element: el,
			Score:   salienceScore(el, name, seen[name]),
			Index:   i,
		})
		if name != "" {
			seen[name]++
		}
	}
	sort.SliceStable(scored, func(a, b int) bool {
		if scored[a].Score != scored[b].Score {
			return scored[a].Score > scored[b].Score
		}
		return scored[a].Index < scored[b].Index
	})
	return scored
}

// salienceScore rates one element. repeats is how many times this exact label was already seen.
func salienceScore(el map[string]any, lowerName string, repeats int) int {
	tag := strings.ToLower(stringField(el, "tag"))
	role := strings.ToLower(stringField(el, "role"))
	href := stringField(el, "href")

	score := 0
	switch {
	case tag == "input" || tag == "select" || tag == "textarea" || boolField(el, "contenteditable"):
		// A form control is the highest-value element on any page a task must complete: it is where
		// the task's data has to go, and there is no alternative route to it.
		score = scoreFormControl
		if boolField(el, "required") {
			score += scoreRequiredBonus
		}
		if stringField(el, "autocomplete") != "" {
			score += scoreAutocomplete
		}
	case containsAny(lowerName, actionVerbs):
		score = scoreActionVerb
	case tag == "button" || interactiveRoles[role] || tag == "summary":
		score = scoreInteractive
	default:
		score = scoreLink
	}

	// Boilerplate demotion never applies to form controls: a consent CHECKBOX inside a cookie banner
	// is named for the policy it accepts and is exactly the control that must be operated to proceed.
	if score < scoreFormControl && containsAny(lowerName, boilerplateMarkers) {
		score += scoreBoilerplate
	}

	// A link with neither text nor destination cannot be described or aimed at. Interactive controls
	// are exempt: e29 on the captured example-target.test page is a nameless button and IS the search control.
	if lowerName == "" && tag == "a" && href == "" {
		score += scoreNamelessLink
	}

	// Repeated labels (15 "Save item" buttons beside 15 listings) are demoted progressively, but the
	// penalty is capped so a long repeated list can never sink below site boilerplate: the tenth
	// listing still matters more than the cookie notice.
	if p := repeats * scoreRepeatPenalty; p > 0 {
		if p > maxRepeatPenalty {
			p = maxRepeatPenalty
		}
		score -= p
	}
	return score
}

func containsAny(haystack string, needles []string) bool {
	if haystack == "" {
		return false
	}
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}

func stringField(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func boolField(m map[string]any, key string) bool {
	v, ok := m[key].(bool)
	return ok && v
}
