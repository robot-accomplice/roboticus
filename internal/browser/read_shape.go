// read_shape.go renders a read_page payload for the model: salience-ordered, bounded, and honest
// about what it left out.
//
// It replaces a blind `s[:20000]` string cut over what is, for read_page, a JSON DOCUMENT. That cut
// had three separate faults, and the byte budget was only the least of them:
//
//  1. It truncated in DOM ORDER, so on a long page the elements that gate progress -- which sit
//     below the site's nav, listings and chrome -- were the first thing dropped. On the captured
//     example-target.test page the "Apply" button is element 98 of 144.
//  2. It cut a JSON document mid-structure, handing the model a payload that does not parse. The
//     metadata copy stayed valid; the thing the model actually reads did not.
//  3. It spent ~60 bytes of envelope per element (`{"name":...,"ref":...,"role":"","tag":...}`) on
//     what the model needs as about 25.
//
// Ranking decides ORDER; the budget decides how much is shown. Neither removes an element from the
// agent's reach: the actuable ref set is registered in the browser layer from the FULL element list
// (navProvenance.currentRefs), so an element omitted from this rendering is still clickable if the
// agent asks for it. That separation is what makes bounding safe here and is why this shapes the
// model's VIEW rather than the browser's state.
package browser

import (
	"encoding/json"
	"fmt"
	"strings"
)

// readPageEnvelope is the shape cdpReadPage returns. A payload that does not match it is not a page
// read (browser_evaluate shares the same scrub path), and the caller falls back to the plain clamp.
type readPageEnvelope struct {
	Result struct {
		Value struct {
			URL      string           `json:"url"`
			Title    string           `json:"title"`
			Elements []map[string]any `json:"elements"`
			More     int              `json:"more"`
		} `json:"value"`
	} `json:"result"`
}

// ShapeReadPageForModel renders a redacted read_page payload within maxChars, highest-salience
// elements first. ok=false means the payload was not a page read and the caller should fall back.
//
// It takes the ALREADY-REDACTED bytes: redaction must run over the whole document before anything
// is dropped or reordered, or a secret can be split across a cut or reordered out of the redactor's
// reach. That ordering is a pre-existing invariant of scrubBrowserData and this preserves it.
func ShapeReadPageForModel(redacted []byte, maxChars int) (string, bool) {
	var env readPageEnvelope
	if err := json.Unmarshal(redacted, &env); err != nil {
		return "", false
	}
	v := env.Result.Value
	if len(v.Elements) == 0 {
		// A real page read with no elements is possible (a shell), but so is a non-page payload that
		// happens to parse. Decline rather than render an empty list that claims to be a page.
		return "", false
	}

	var b strings.Builder
	fmt.Fprintf(&b, "url: %s\ntitle: %s\n%d interactive elements, most decision-relevant first:\n",
		v.URL, v.Title, len(v.Elements))

	ranked := RankBySalience(v.Elements)
	shown := 0
	for _, s := range ranked {
		line := renderElementLine(s.Element)
		// Reserve room for the omission footer so the budget is never blown by the honesty note.
		if b.Len()+len(line)+omissionFooterReserve > maxChars {
			break
		}
		b.WriteString(line)
		shown++
	}

	omitted := len(ranked) - shown
	if omitted > 0 || v.More > 0 {
		// Declare BOTH kinds of omission, and say the elements remain usable. A reader told only
		// "truncated" cannot tell whether what it needs is missing, and one that believes an omitted
		// element is unreachable will not ask for it -- it will re-read the page instead, which is
		// the churn this whole line of work exists to remove.
		fmt.Fprintf(&b, "[%d lower-salience elements not shown here", omitted)
		if v.More > 0 {
			fmt.Fprintf(&b, "; %d more were beyond the page-read cap", v.More)
		}
		b.WriteString(". All refs above remain valid; refs not shown are still clickable if you know them.]\n")
	}
	return b.String(), true
}

// omissionFooterReserve is the room kept for the closing note. Sized generously: overshooting the
// budget to admit an omission is a smaller fault than silently omitting the admission.
const omissionFooterReserve = 200

// renderElementLine is the compact per-element form: ref, tag/role, name, and only the attributes
// that change how the element is operated. The JSON envelope spent ~60 bytes an element on this;
// this spends about 25, which is a straight multiplier on every web turn.
func renderElementLine(el map[string]any) string {
	ref := stringField(el, "ref")
	kind := stringField(el, "tag")
	if role := stringField(el, "role"); role != "" && role != kind {
		kind = role
	}
	if t := stringField(el, "type"); t != "" && t != kind {
		kind += "/" + t
	}
	line := ref + " " + kind
	if name := strings.TrimSpace(stringField(el, "name")); name != "" {
		line += " " + quoteLabel(name)
	}
	// Carried because they change how a field must be filled, not for completeness.
	if boolField(el, "required") {
		line += " required"
	}
	if ac := stringField(el, "autocomplete"); ac != "" {
		line += " autocomplete=" + ac
	}
	// File inputs cannot be populated by browser_type; naming the upload tool right on the
	// element line steers models to browser_set_file_input on the first attempt (KOP-83).
	if strings.EqualFold(stringField(el, "tag"), "input") && strings.EqualFold(stringField(el, "type"), "file") {
		line += " [use browser_set_file_input]"
	}
	return line + "\n"
}

// quoteLabel wraps a name in quotes without escaping every non-ASCII rune the way strconv.Quote
// does -- an escaped French or German label is unreadable to the model and costs more bytes than
// the text it encodes.
func quoteLabel(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `'`) + `"`
}
