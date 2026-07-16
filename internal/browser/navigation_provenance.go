package browser

import (
	"encoding/json"
	"net/url"
	"strings"
	"sync"
)

// navProvenance is the read-first TOOL CONTRACT for browser_navigate. It tracks which URLs the agent
// has actually OBSERVED — a page it read, or a link href on such a page — and which site origins it has
// already entered. browser_navigate then permits the first entry to any site plus any observed URL, and
// refuses a URL the agent never saw. This is not a behavioral guard on a correct action: it makes the
// navigate tool refuse a FABRICATED url — the recurring failure where a model that ignores the
// read-first shaping invents a plausible deep link (example-target.test/search?query=…, /listing/<slug>.html) instead
// of reading the page and following a real ref. The rejection message steers back to read-first.
type navProvenance struct {
	mu       sync.Mutex
	observed map[string]struct{} // normalized URLs seen on a read page (the page url + its link hrefs)
	origins  map[string]struct{} // scheme://host the agent has already entered
	// readSinceNav records that a browser_read_page has run since the last hard navigation, i.e. the
	// agent has been handed element refs for the current page. This is browser Go state (not the in-page
	// data-rbt-ref stamps), so it survives an SPA re-render that wipes the stamps.
	readSinceNav bool
	// currentRefs is the exact set of element refs (e0, e1, ...) the LATEST read_page handed the agent
	// for this page. It is the live vocabulary of real, actionable references: a click/type ref outside
	// this set is a fabrication. It exists so the actuation tool-call decode can be SHAPED (the ref
	// parameter constrained to this enum), making a fabricated ref unrepresentable at generation rather
	// than rejected after the fact. Cleared on a hard navigation (the prior page's refs are gone).
	currentRefs []string
}

func newNavProvenance() *navProvenance {
	return &navProvenance{observed: map[string]struct{}{}, origins: map[string]struct{}{}}
}

// navReadFirstError is the message returned when browser_navigate refuses an unobserved URL. It names
// what to do instead so the model corrects rather than retries the same fabricated URL.
func navReadFirstError(target string) string {
	return "navigation refused: you have not observed " + target + " on any page you read. Do NOT guess or construct a URL. Open the site's homepage, call browser_read_page, and follow a link you can actually see (browser_click by its ref), or use a URL the operator gave you."
}

// normalizeURL reduces a URL to scheme://host/path?query (lowercased host, fragment dropped, a trailing
// slash trimmed off non-root paths) so an observed link and a navigate target compare equal despite
// trivial differences. Returns "" for an unparseable or host-less (relative) URL.
// NormalizeURL is the canonical page identity used across the tree: lowercased scheme+host, a
// trailing slash trimmed, and the query PRESERVED (a query-param listing id must not collapse two
// distinct postings onto one key).
//
// Exported so the actuation ledger keys terminal outcomes on the same identity navigation
// provenance already uses, rather than growing a second normalizer that could drift from it.
func NormalizeURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	path := u.EscapedPath()
	if len(path) > 1 {
		path = strings.TrimRight(path, "/")
	}
	out := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + path
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}

func originOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

// record marks a URL as observed (a page the agent read, or a link on it).
func (p *navProvenance) record(raw string) {
	if n := NormalizeURL(raw); n != "" {
		p.mu.Lock()
		p.observed[n] = struct{}{}
		p.mu.Unlock()
	}
}

// recordFromReadResult extracts the page URL and every link href from a browser_read_page CDP result
// envelope and records them as observed, so the agent can navigate to any link it can actually see.
func (p *navProvenance) recordFromReadResult(data json.RawMessage) {
	var env struct {
		Result struct {
			Value struct {
				URL      string `json:"url"`
				Elements []struct {
					Ref  string `json:"ref"`
					Href string `json:"href"`
				} `json:"elements"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return
	}
	p.record(env.Result.Value.URL)
	refs := make([]string, 0, len(env.Result.Value.Elements))
	for _, el := range env.Result.Value.Elements {
		if el.Href != "" {
			p.record(el.Href)
		}
		if el.Ref != "" {
			refs = append(refs, el.Ref)
		}
	}
	p.mu.Lock()
	p.currentRefs = refs
	p.mu.Unlock()
}

// refs returns a copy of the live ref set from the latest read (empty if no read since the last nav).
func (p *navProvenance) refs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.currentRefs) == 0 {
		return nil
	}
	out := make([]string, len(p.currentRefs))
	copy(out, p.currentRefs)
	return out
}

// markReadStamped records that a browser_read_page has run for the current page (refs handed to the
// agent), arming the selector curb.
func (p *navProvenance) markReadStamped() {
	p.mu.Lock()
	p.readSinceNav = true
	p.mu.Unlock()
}

// clearReadStamped runs on a hard navigation: the page changed, so the prior page's refs are gone and
// the live ref set is emptied until the new page is read.
func (p *navProvenance) clearReadStamped() {
	p.mu.Lock()
	p.readSinceNav = false
	p.currentRefs = nil
	p.mu.Unlock()
}

// invalidateRefsOnActuation runs after a click: the refs the agent holds describe the PRE-click DOM,
// and a click is exactly what changes it. Recorded consequence of not doing this (2026-07-16): the
// agent read a job posting, clicked "Apply", the site swapped the DOM in place (an SPA route change,
// so no Page.navigate and no clearReadStamped), and the posting's refs stayed live. The operator's
// identity was then typed into the posting's chrome, and every downstream check passed it because the
// refs WERE in the live set. The set was the thing that lied.
//
// This is a presumption, not a detection: we cannot know whether a given click mutated the DOM, and a
// wrong "no" is unrecoverable while a wrong "yes" costs one browser_read_page. So the same thing that
// makes a click useful -- it changes the page -- is what makes the prior refs unusable. Read-first is
// the mechanism: the next ref-targeted action is impossible until a re-read re-arms the set, so a
// stale-ref actuation is never generated rather than caught after the fact.
func (p *navProvenance) invalidateRefsOnActuation() {
	p.clearReadStamped()
}

// hasReadStamped reports whether the agent has read the current page (has refs) since the last hard nav.
func (p *navProvenance) hasReadStamped() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.readSinceNav
}

// allowNavigate reports whether navigating to target is permitted, recording the origin/target as a
// side effect when it is. The first navigation to a site origin is always allowed (the agent must be
// able to open a site); thereafter only URLs the agent has observed pass. An unparseable/relative
// target is not blocked here — the scheme validator owns that.
func (p *navProvenance) allowNavigate(target string) bool {
	n := NormalizeURL(target)
	origin := originOf(target)
	if n == "" || origin == "" {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, entered := p.origins[origin]; !entered {
		p.origins[origin] = struct{}{}
		p.observed[n] = struct{}{}
		return true
	}
	if _, ok := p.observed[n]; ok {
		return true
	}
	return false
}
