package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// trustedClick performs a real user-gesture click via CDP Input.dispatchMouseEvent at
// the target element's viewport center, instead of JavaScript el.click().
//
// el.click() dispatches an UNTRUSTED event (isTrusted=false) and fires only a bare
// click handler. A dispatched mouse press+release is trusted and fires the full
// pointerdown/mousedown/mouseup/click sequence a control may bind. Plain links keep
// working -- a trusted click at their coordinates navigates exactly as before.
func (b *Browser) trustedClick(ctx context.Context, action *BrowserAction) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionClick, Error: errNoCDPSession}
	}

	// Resolve coordinates AND hit-test them. Dispatching a mouse event at a point is not the same
	// guarantee el.click() gave: el.click() always reached the intended element, whereas a
	// coordinate lands on whatever is topmost. A cookie banner, sticky header or modal over the
	// target means the overlay is clicked while we report success -- the agent then believes
	// "Apply" was pressed and fills a form that never opened. elementFromPoint tells us what will
	// actually receive the event; the viewport check catches an element scrollIntoView could not
	// bring on-screen (position:fixed, or a scroll container), where a negative coordinate would
	// otherwise dispatch happily into nothing.
	coordScript := fmt.Sprintf(`(function(){
		var el=%s;
		if(!el)throw new Error(%q);
		el.scrollIntoView({block:'center',inline:'center'});
		var r=el.getBoundingClientRect();
		if(r.width===0&&r.height===0)throw new Error('element has no layout box (hidden or detached)');
		var x=r.left+r.width/2, y=r.top+r.height/2;
		if(x<0||y<0||x>innerWidth||y>innerHeight)throw new Error('element is outside the viewport at ('+Math.round(x)+','+Math.round(y)+') and cannot be clicked; scroll it into view first');
		var top=document.elementFromPoint(x,y);
		var covered=!top||!(top===el||el.contains(top)||top.contains(el));
		var by='';
		if(covered&&top){by=(top.tagName||'').toLowerCase()+(top.id?'#'+top.id:'')+(top.className&&top.className.slice?'.'+String(top.className).trim().split(/\s+/)[0]:'');}
		var desc=(el.tagName||'').toLowerCase();
		if(el.id)desc+='#'+el.id;
		var nm=el.getAttribute&&el.getAttribute('name');if(nm)desc+='[name='+nm+']';
		var label=((el.getAttribute&&(el.getAttribute('aria-label')||el.getAttribute('value')))||el.value||el.textContent||'').replace(/\s+/g,' ').trim().slice(0,80);
		return {x:x,y:y,covered:covered,by:by,tag:(el.tagName||'').toLowerCase(),desc:desc,label:label};
	})()`, elementLookupJS(action), staleRefError)

	raw, err := b.session.SendCommand(ctx, "Runtime.evaluate", map[string]any{
		cdpParamExpression:    coordScript,
		cdpParamReturnByValue: true,
	})
	if err != nil {
		return ActionResult{Action: ActionClick, Error: err.Error()}
	}
	if msg := evalExceptionText(raw); msg != "" {
		return ActionResult{Action: ActionClick, Error: msg}
	}
	var ev struct {
		Result struct {
			Value struct {
				X       float64 `json:"x"`
				Y       float64 `json:"y"`
				Covered bool    `json:"covered"`
				By      string  `json:"by"`
				Tag     string  `json:"tag"`
				Desc    string  `json:"desc"`
				Label   string  `json:"label"`
			} `json:"value"`
		} `json:"result"`
	}
	if e := json.Unmarshal(raw, &ev); e != nil {
		return ActionResult{Action: ActionClick, Error: "could not resolve click coordinates: " + e.Error()}
	}
	x, y := ev.Result.Value.X, ev.Result.Value.Y
	if ev.Result.Value.Covered {
		// Refuse rather than dispatch into an overlay and call it success. Naming the covering
		// element lets the agent deal with it (dismiss the banner, close the modal) instead of
		// proceeding on the false belief that the control was pressed.
		covering := ev.Result.Value.By
		if covering == "" {
			covering = "another element"
		}
		return ActionResult{Action: ActionClick,
			Error: fmt.Sprintf("element is covered by %s at the click point, so the click would hit that instead; dismiss the overlay (cookie banner, modal, sticky header) and retry", covering)}
	}

	// Trusted move -> press -> release at the element center. clickCount:1 on both press
	// and release is what makes it a click rather than a bare button-down.
	for _, mouse := range []map[string]any{
		{"type": "mouseMoved", "x": x, "y": y, "button": "none", "buttons": 0},
		{"type": "mousePressed", "x": x, "y": y, "button": "left", "buttons": 1, "clickCount": 1},
		{"type": "mouseReleased", "x": x, "y": y, "button": "left", "buttons": 0, "clickCount": 1},
	} {
		if _, err := b.session.SendCommand(ctx, "Input.dispatchMouseEvent", mouse); err != nil {
			// A press/release that was delivered but unconfirmed may have actuated. Report it as
			// unconfirmed with a re-read instruction, NOT a plain failure: a bare "context
			// canceled" leads a weak model to re-click and double-fire a submit.
			if errors.Is(err, ErrSentUnconfirmed) {
				// This is the audit trail's MOST important case, not a throwaway failure: an
				// unconfirmed click at the turn boundary may have autonomously actuated (a submit),
				// and it is exactly the "un-root-causable autonomous submission" the RCA-1 audit
				// exists for. Attach the resolved element + coordinates already in hand (post-URL is
				// unavailable -- the same cancellation that raised ErrSentUnconfirmed would fail the
				// document.URL read -- so omit it rather than spend a doomed call on a dead ctx).
				audit := clickAudit{X: x, Y: y, Tag: ev.Result.Value.Tag, Element: ev.Result.Value.Desc, Label: ev.Result.Value.Label}
				data, _ := json.Marshal(audit)
				return ActionResult{Action: ActionClick, Unconfirmed: true, Data: data,
					Error: "the click was dispatched but its result was not confirmed before the turn ended, so it MAY have taken effect; read the page to check the current state before clicking again"}
			}
			return ActionResult{Action: ActionClick, Error: err.Error()}
		}
	}
	// RCA-1: record WHAT was clicked and WHERE it led, in the structured result, not just prose.
	// trustedClick already resolved the exact coordinates and the target element's identity above;
	// discarding them left the tool_calls ledger reading only "Clicked ref e12" against a ref that
	// is reassigned every read, so an autonomous submission could not be root-caused after the fact.
	// Capture coordinates, the resolved element descriptor, and the post-click document.URL.
	audit := clickAudit{
		X: ev.Result.Value.X, Y: ev.Result.Value.Y,
		Tag: ev.Result.Value.Tag, Element: ev.Result.Value.Desc, Label: ev.Result.Value.Label,
		URL: b.documentURL(ctx),
	}
	data, _ := json.Marshal(audit)
	return ActionResult{Action: ActionClick, Success: true, Data: data}
}

// clickAudit is the durable record of a trusted click: the resolved element (so a reassigned ref
// is not the only identifier), the viewport coordinates the event was dispatched at, and the page
// URL immediately after -- the four facts an RCA of an autonomous actuation needs.
type clickAudit struct {
	Tag     string  `json:"tag,omitempty"`
	Element string  `json:"element,omitempty"`
	Label   string  `json:"label,omitempty"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	URL     string  `json:"post_click_url,omitempty"`
}

// documentURL reads the live document.URL after an actuation. Best-effort: a failure returns "" so
// the click still records its element and coordinates rather than failing the whole action.
func (b *Browser) documentURL(ctx context.Context) string {
	raw, err := b.session.SendCommand(ctx, "Runtime.evaluate", map[string]any{
		"expression":    "document.URL",
		"returnByValue": true,
	})
	if err != nil {
		return ""
	}
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return ""
	}
	return ev.Result.Value
}

// listPageTargets returns every "page" CDP target (tab) currently open on the endpoint.
func listPageTargets(baseURL string) ([]CdpTarget, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(baseURL + "/json/list")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var targets []CdpTarget
	if err := json.Unmarshal(body, &targets); err != nil {
		return nil, err
	}
	pages := make([]CdpTarget, 0, len(targets))
	for _, t := range targets {
		if t.Type == cdpTargetTypePage && t.WebSocketDebuggerURL != "" {
			pages = append(pages, t)
		}
	}
	return pages, nil
}

// isFollowableURL reports whether a newly opened window carries real content worth
// switching the session to. Blocked or not-yet-navigated popups sit at about:blank or
// a chrome:// surface; adopting one loses the working page for a blank one.
func isFollowableURL(raw string) bool {
	u := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")
}

// pageTargetIDs snapshots the set of open page-target IDs, for detecting a tab a click opens.
// Returns nil -- NOT an empty map -- when the tab list could not be read, so callers can tell
// "no tabs were open" from "I could not tell what was open". They are opposite facts: an empty
// snapshot makes every tab look newly-opened, so a transient /json/list failure would send the
// session off to an arbitrary tab the agent never chose, and report the action as successful.
func (b *Browser) pageTargetIDs() map[string]struct{} {
	pages, err := listPageTargets(b.cdpURL(""))
	if err != nil {
		log.Warn().Err(err).Msg("browser: could not list tabs before action; not following any new tab this action")
		return nil
	}
	ids := map[string]struct{}{}
	for _, t := range pages {
		ids[t.ID] = struct{}{}
	}
	return ids
}

// followNewTab re-points the CDP session to a page target that appeared AFTER `before`
// -- i.e. a tab the click just opened. example-target.test "Quick submit" (and many web-app next-steps)
// open in a fresh tab; without following it the session stays pinned to the old tab and
// every read_page is blind to the flow that actually opened, so the click reads as a
// silent no-op (the v1.6.0 apply blocker). Best-effort: if no new tab registers within the
// short poll window, the session is left unchanged, so an ordinary click costs one quick
// /json/list check and nothing else.
func (b *Browser) followNewTab(ctx context.Context, before map[string]struct{}) {
	var found *CdpTarget
	for i := 0; i < 4; i++ {
		pages, err := listPageTargets(b.cdpURL(""))
		if err == nil {
			for j := range pages {
				if _, seen := before[pages[j].ID]; seen {
					continue
				}
				// Only adopt a window that actually carries content. A popup the browser
				// BLOCKED, or one that has not navigated yet, sits at about:blank or
				// chrome://new-tab-page; switching to it would strand the agent on a blank
				// page and lose the page it was working -- strictly worse than not
				// following. Keep looking: a real popup usually navigates within a tick.
				if !isFollowableURL(pages[j].URL) {
					continue
				}
				found = &pages[j]
				break
			}
		}
		if found != nil {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
	if found == nil {
		return
	}

	if err := b.attachToTarget(found); err != nil {
		log.Warn().Err(err).Str("url", found.URL).Msg("browser: could not attach to newly opened tab")
		return
	}
	// TELL THE AGENT it moved. Following is otherwise completely invisible: the session
	// changes tabs while the agent still believes it is on the page it clicked from, and it
	// then reasons about -- and reports on -- a page it is not looking at. Following without
	// this signal is only half the mechanism.
	b.addNotice("tab", "a click opened a new tab and the browser switched to it: "+found.URL+
		" (browser_tabs lists open tabs, browser_switch_tab moves between them)")
	log.Info().Str("url", found.URL).Msg("browser: followed click into a new tab")
}
