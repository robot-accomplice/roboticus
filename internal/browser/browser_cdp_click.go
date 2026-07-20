package browser

import (
	"context"
	"encoding/json"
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
		return ActionResult{Action: ActionClick, Error: "no CDP session"}
	}

	// Resolve the element to its viewport-center coordinates (CSS px), scrolling it into
	// view first so the point is on-screen. block:'center' keeps it clear of sticky headers.
	coordScript := fmt.Sprintf(`(function(){
		var el=%s;
		if(!el)throw new Error(%q);
		el.scrollIntoView({block:'center',inline:'center'});
		var r=el.getBoundingClientRect();
		if(r.width===0&&r.height===0)throw new Error('element has no layout box (hidden or detached)');
		return {x:r.left+r.width/2,y:r.top+r.height/2};
	})()`, elementLookupJS(action), staleRefError)

	raw, err := b.session.SendCommand(ctx, "Runtime.evaluate", map[string]any{
		"expression":    coordScript,
		"returnByValue": true,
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
				X float64 `json:"x"`
				Y float64 `json:"y"`
			} `json:"value"`
		} `json:"result"`
	}
	if e := json.Unmarshal(raw, &ev); e != nil {
		return ActionResult{Action: ActionClick, Error: "could not resolve click coordinates: " + e.Error()}
	}
	x, y := ev.Result.Value.X, ev.Result.Value.Y

	// Trusted move -> press -> release at the element center. clickCount:1 on both press
	// and release is what makes it a click rather than a bare button-down.
	for _, mouse := range []map[string]any{
		{"type": "mouseMoved", "x": x, "y": y, "button": "none", "buttons": 0},
		{"type": "mousePressed", "x": x, "y": y, "button": "left", "buttons": 1, "clickCount": 1},
		{"type": "mouseReleased", "x": x, "y": y, "button": "left", "buttons": 0, "clickCount": 1},
	} {
		if _, err := b.session.SendCommand(ctx, "Input.dispatchMouseEvent", mouse); err != nil {
			return ActionResult{Action: ActionClick, Error: err.Error()}
		}
	}
	return ActionResult{Action: ActionClick, Success: true}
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
		if t.Type == "page" && t.WebSocketDebuggerURL != "" {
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
func (b *Browser) pageTargetIDs() map[string]struct{} {
	ids := map[string]struct{}{}
	pages, err := listPageTargets(b.cdpURL(""))
	if err != nil {
		return ids
	}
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

	timeout := time.Duration(b.cfg.TimeoutSeconds) * time.Second
	// Background, NOT the per-action ctx: ConnectCdp ties the session's read loop to the
	// context it is handed, and the action's context is canceled the moment this request
	// finishes. Binding the session to it kills the read loop immediately, after which
	// every later command hangs until timeout, trips the recovery path, and restarts the
	// whole browser -- destroying the very tab we just followed into.
	sess, err := ConnectCdp(context.Background(), found.WebSocketDebuggerURL, timeout)
	if err != nil {
		log.Warn().Err(err).Str("url", found.URL).Msg("browser: could not attach to newly opened tab")
		return
	}
	old := b.session
	b.setState(true, sess, "")
	for _, domain := range []string{"Page.enable", "Runtime.enable", "Network.enable"} {
		if _, err := sess.SendCommand(ctx, domain, nil); err != nil {
			log.Warn().Err(err).Str("domain", domain).Msg("browser: enable CDP domain on followed tab")
		}
	}
	// The followed tab needs the same page-initiative handling as the original, or the
	// window we just moved into is one unanswered confirm() away from a wedged renderer.
	b.registerSessionEvents(ctx, sess)
	if old != nil {
		old.Close()
	}
	// The new tab was reached by a user-driven click, so its URL is legitimately observed:
	// record it as current so read_page targets it and the read-first nav guard stays consistent.
	b.nav.setCurrent(found.URL)
	log.Info().Str("url", found.URL).Msg("browser: followed click into a new tab")
}
