// Code organization: the page MAP (what is actionable) and the page TEXT (what it says) are two
// different questions, answered by two tools. Split from browser_cdp_commands.go (~500-line cap).
package browser

import "encoding/json"

// readTextJS answers "what does this page say". It is the prose half of the old read_page, split out
// so the map can be prose-less: an agent that has to ingest and reason about page content asks for it
// deliberately, instead of every actuation read carrying 6.5KB of narrative in front of the refs.
//
// It deliberately does NOT stamp data-rbt-ref. Reading text must not re-number the live ref set out
// from under the agent -- that would make a read-for-content silently invalidate the map it is holding.
const readTextJS = `(function(){
  var txt=(document.body?document.body.innerText:'').replace(/\n\s*\n\s*\n+/g,'\n\n');
  return {url:document.URL,title:document.title,text:txt};
})()`

// stripHrefsForModel removes every element's href from a read_page payload before it reaches the model.
//
// The model cannot use an href: it acts on a REF. Meanwhile hrefs are 31% of the map (3,358 of 10,580
// chars across 87 elements on the recorded example-target.test listing page), and showing a model 87 real URLs is
// showing it the patterns to build a fabricated one from -- this run's agent invented
// example-target.test/submission/analyst... twice before the read-first contract refused it. (That link is a
// suspicion, not a measured finding; the 31% is measured.)
//
// ORDER IS LOAD-BEARING: this runs AFTER navProvenance.recordFromReadResult. Provenance is what makes
// an observed link navigable, so stripping first would make every real link on the page unobserved and
// browser_navigate would refuse all of them. The hrefs still do their job; they just do it server-side.
//
// ok=false leaves the payload untouched: one we cannot parse is one we must not mangle.
func stripHrefsForModel(data json.RawMessage) (json.RawMessage, bool) {
	var env struct {
		Result struct {
			Type  string `json:"type"`
			Value struct {
				URL      string           `json:"url"`
				Title    string           `json:"title"`
				Elements []map[string]any `json:"elements"`
				More     int              `json:"more,omitempty"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, false
	}
	for _, el := range env.Result.Value.Elements {
		delete(el, "href")
	}
	out, err := json.Marshal(env)
	if err != nil {
		return nil, false
	}
	return out, true
}
