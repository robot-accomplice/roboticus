// Code organization: the page MAP (what is actionable) and the page TEXT (what it says) are two
// different questions, answered by two tools. Split from browser_cdp_commands.go (~500-line cap).
package browser

import "encoding/json"

// readTextJS answers "what does this page say". It is the prose half of the old read_page, split out
// so the map can be prose-less: an agent that has to ingest and reason about page content asks for it
// deliberately, instead of every actuation read carrying 6.5KB of narrative in front of the refs.
//
// It is a READING-MODE projection, not a text dump (KOP-80 (#313)). document.body.innerText carries the whole
// page including nav, header, footer and sidebars -- the same chrome that made a read_page result ~88
// elements on the recorded listing page, mostly boilerplate. The model reads this to ORIENT before it
// acts, so chrome is pure cost: it lengthens the prompt and buries the content the decision turns on.
//
// Strategy, cheapest first: prefer a semantic main region (article / main / [role=main]) when it holds
// real content, else fall back to the body; either way remove chrome from a CLONE.
//
// IT WALKS THE LIVE TREE AND REMOVES NOTHING, and both halves of that are load-bearing.
//
// Removing chrome from the live DOM would mutate the page the agent is about to act on and destroy the
// elements its refs point at -- a reader must never change what it reads. The obvious defence,
// pruning a cloneNode(true), was implemented first and is WRONG: innerText is layout-aware, and a
// detached clone has no layout, so it degrades toward textContent and starts including hidden content.
// Measured on a real page before this shipped: the cloned-and-pruned projection came out at 50,038
// characters against 33,397 for the raw body -- a 50% INCREASE, from collapsed navboxes and hidden
// mobile elements that innerText would never have shown. The source-string tests passed throughout.
//
// So it skips chrome subtrees while reading innerText from LIVE nodes. Measured after the fix:
// 21% smaller on a chrome-heavy article page, 1% on a content-dominated one (correct -- a dense
// document has little chrome to strip), live DOM untouched on both.
//
// It fails SAFE: if pruning leaves less than MIN_MAIN characters the un-pruned text is returned
// instead, because an over-aggressive selector on an unusual layout must degrade to "too much text"
// rather than to an empty page that reads as a blank document. The `mode` field reports which path
// produced the text so a bad projection is diagnosable from recorded state rather than guessed at.
//
// It deliberately does NOT stamp data-rbt-ref. Reading text must not re-number the live ref set out
// from under the agent -- that would make a read-for-content silently invalidate the map it is holding.
const readTextJS = `(function(){
  var CHROME='nav,header,footer,aside,script,style,noscript,form,iframe,svg,[role=navigation],[role=banner],[role=contentinfo],[aria-hidden=true]';
  var MIN_MAIN=200;
  function clean(s){return (s||'').replace(/\n\s*\n\s*\n+/g,'\n\n').trim();}
  function collect(node,out){
    for(var i=0;i<node.children.length;i++){
      var c=node.children[i];
      if(c.matches(CHROME)) continue;
      if(c.querySelector(CHROME)) { collect(c,out); }
      else { var t=c.innerText; if(t&&t.trim()) out.push(t); }
    }
  }
  var mode='body';
  var main=document.querySelector('article')||document.querySelector('main')||document.querySelector('[role=main]');
  var el=(main&&clean(main.innerText).length>=MIN_MAIN)?(mode='main',main):document.body;
  var parts=[]; if(el){collect(el,parts);}
  var txt=clean(parts.join('\n'));
  if(txt.length<MIN_MAIN&&el){txt=clean(el.innerText);mode=mode+'-unpruned';}
  return {url:document.URL,title:document.title,text:txt,mode:mode};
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
