package browser

import (
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"
)

// navProvenance is the read-first TOOL CONTRACT for browser_navigate. It tracks which URLs the agent
// has actually OBSERVED — a page it read, or a link href on such a page — and which site origins it has
// already entered. browser_navigate then permits the first entry to any site plus any observed URL, and
// refuses a URL the agent never saw. This is not a behavioral guard on a correct action: it makes the
// navigate tool refuse a FABRICATED url — the recurring failure where a model that ignores the
// read-first shaping invents a plausible deep link (example-target.test/search?query=…, /listing/<slug>.html) instead
// of reading the page and following a real ref. The rejection message steers back to read-first.
type navProvenance struct {
	mu          sync.Mutex
	observed    map[string]struct{}       // normalized URLs seen on a read page (the page url + its link hrefs)
	origins     map[string]struct{}       // scheme://host the agent has already entered
	entries     map[string]LinkGraphEntry // persisted link graph entries (KOP-161), written only by real reads
	persistPath string                    // framework-owned JSON path in browser ProfileDir (outside workspace)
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
	// currentURL is the page the agent is ON, normalized -- distinct from `observed`, which is the SET
	// of every url it may navigate to. The actuation ledger keys on this: a terminal outcome is a fact
	// about a PAGE, and nothing at the tools chokepoint could name the page before this existed (which
	// is why the ledger sat built-but-unwired: its own primary key was unreachable).
	currentURL string
	// actuatedSinceRead records that an actuation has LANDED since the last read_page. While set, a
	// ref-targeted action is refused: the refs the agent holds describe the pre-actuation page, so a
	// ref is a claim about an element it has not observed. Cleared by a read, set by a landed click.
	actuatedSinceRead bool
}

func newNavProvenance() *navProvenance {
	return &navProvenance{
		observed: map[string]struct{}{},
		origins:  map[string]struct{}{},
		entries:  map[string]LinkGraphEntry{},
	}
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
// distinct records onto one key).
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

// setCurrent records the page the agent is now ON (and marks it observed). Called where the browser
// genuinely knows: a navigation, and a read_page result's own url.
func (p *navProvenance) setCurrent(raw string) {
	p.record(raw)
	if n := NormalizeURL(raw); n != "" {
		p.mu.Lock()
		p.currentURL = n
		p.mu.Unlock()
	}
}

// current returns the normalized page the agent is on ("" if it has not been anywhere yet).
func (p *navProvenance) current() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.currentURL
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
				Title    string `json:"title"`
				Elements []struct {
					Ref  string `json:"ref"`
					Name string `json:"name"`
					Href string `json:"href"`
				} `json:"elements"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return
	}
	now := time.Now().UTC()
	p.setCurrent(env.Result.Value.URL)
	refs := make([]string, 0, len(env.Result.Value.Elements))
	p.mu.Lock()
	if env.Result.Value.URL != "" {
		p.recordObservedEntryLocked(env.Result.Value.URL, env.Result.Value.Title, true, now)
	}
	for _, el := range env.Result.Value.Elements {
		if el.Href != "" {
			p.recordObservedEntryLocked(el.Href, el.Name, false, now)
		}
		if el.Ref != "" {
			refs = append(refs, el.Ref)
		}
	}
	p.currentRefs = refs
	p.saveLinkGraphLocked(now)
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
// agent), arming the selector curb. It also reopens ref-targeted actuation: the agent has now OBSERVED
// what the refs mean, which is the whole precondition staleRefCurbRefusal enforces.
func (p *navProvenance) markReadStamped() {
	p.mu.Lock()
	p.readSinceNav = true
	p.actuatedSinceRead = false
	p.mu.Unlock()
}

// markActuated records that an actuation LANDED, closing the gate on ref-targeted actions until the
// agent reads the page again. Called only on a successful click: an action that never fired (a curb
// refusal, a stale ref) changed nothing and must not cost a re-read.
func (p *navProvenance) markActuated() {
	p.mu.Lock()
	p.actuatedSinceRead = true
	p.mu.Unlock()
}

// staleRefCurbRefusal refuses a ref-targeted action taken after an actuation with no intervening read.
//
// The failure it exists to stop, recorded 2026-07-16 14:31 (see read_since_actuation_test.go): the
// agent clicked e33 "Apply", never re-read, and typed its identity fields onto e34..e41 -- one field
// per consecutive ref, in order, on refs it had never observed as a form. Those refs WERE live (a read
// 14 seconds earlier armed them), so the grounding check passed them; they simply meant something
// else. A ref is a claim about what an element IS, and after an actuation the agent's basis for that
// claim is a page it has not looked at.
//
// It FAILS CLOSED, and deliberately leaves currentRefs and readSinceNav intact. The reverted first
// attempt (cadff481) enforced this by CLEARING the ref set, which fails open: constrainBrowserRefsToLiveSet,
// enforceGroundedActuationRef and selectorCurbRefusal all treat an empty set as "nothing to shape" and
// disarm together, handing back the CSS-selector lever. Refusing adds a check; clearing removed three.
//
// This is a guard, not shaping: the model can still emit a stale ref and be refused. Shaping it away
// (dropping the stale enum at decode) is the better mechanism and is not done here -- the obvious
// route, emptying the ref enum, is exactly the fail-open that was just reverted.
func (p *navProvenance) staleRefCurbRefusal(action *BrowserAction) *ActionResult {
	if action == nil || action.Ref == "" {
		return nil // a selector action is the selector curb's business
	}
	p.mu.Lock()
	gated := p.actuatedSinceRead
	p.mu.Unlock()
	if !gated {
		return nil
	}
	return &ActionResult{Error: staleRefCurbError}
}

// staleRefCurbError names the way out, so the model re-reads rather than retrying the same ref.
const staleRefCurbError = "action refused: you have acted on this page (a click) and have NOT read it since, so " +
	"the element refs you hold describe the page as it was BEFORE that action. Do NOT guess which ref a " +
	"field is now, and do NOT assume a form appeared at the next refs in sequence. Call browser_read_page " +
	"first and target a ref from that new result."

// clearReadStamped runs on a hard navigation: the page changed, so the prior page's refs are gone and
// the live ref set is emptied until the new page is read.
func (p *navProvenance) clearReadStamped() {
	p.mu.Lock()
	p.readSinceNav = false
	p.currentRefs = nil
	p.mu.Unlock()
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
