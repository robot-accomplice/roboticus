package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// attachToTarget re-points the CDP session at another page target and brings it to
// the front. Shared by the automatic tab-follow and the explicit tab switch so both
// paths set the session up identically -- domains enabled, page-initiative handler
// registered, nav provenance updated -- rather than one of them quietly skipping a
// step (a followed tab without dialog handling is one confirm() from a wedged page).
//
// The session is bound to context.Background(), NEVER a per-action context: ConnectCdp
// ties the read loop to the context it is given, and an action's context is canceled as
// soon as that request finishes, which would kill the new session's read loop and hang
// every later command.
func (b *Browser) attachToTarget(t *CdpTarget) error {
	timeout := time.Duration(b.cfg.TimeoutSeconds) * time.Second
	sess, err := ConnectCdp(context.Background(), t.WebSocketDebuggerURL, timeout)
	if err != nil {
		return fmt.Errorf("attach to tab: %w", err)
	}
	ctx := context.Background()
	old := b.session
	b.setState(true, sess, "")
	for _, domain := range []string{"Page.enable", "Runtime.enable", "Network.enable"} {
		if _, err := sess.SendCommand(ctx, domain, nil); err != nil {
			log.Warn().Err(err).Str("domain", domain).Msg("browser: enable CDP domain on attached tab")
		}
	}
	b.registerSessionEvents(ctx, sess)
	if old != nil {
		old.Close()
	}
	// Bring the tab to the front so what the operator sees matches what the agent drives.
	if _, err := b.httpGet(b.cdpURL("/json/activate/" + t.ID)); err != nil {
		log.Debug().Err(err).Msg("browser: could not activate tab (cosmetic)")
	}
	b.setCurrentTargetID(t.ID)
	b.nav.setCurrent(t.URL)
	// Refs belong to the page they were READ from, so changing tabs invalidates them. Done HERE,
	// where the automatic follow and the explicit switch both converge -- switch_tab called this
	// and the auto-follow did not, so a browser_type whose onchange opened a popup left the old
	// page's refs armed and let the agent "click" a ref describing a page it was no longer on.
	b.nav.markActuated()
	return nil
}

// cdpListTabs reports every open tab and which one the agent is currently driving.
// Without this the agent cannot tell that a second tab exists, or that the session was
// moved into one -- it reasons about a page it is not on, which is precisely how a
// two-site workflow (apply on one portal, file on another) goes wrong.
func (b *Browser) cdpListTabs(_ context.Context) ActionResult {
	pages, err := listPageTargets(b.cdpURL(""))
	if err != nil {
		return ActionResult{Action: ActionListTabs, Error: err.Error()}
	}
	currentID := b.CurrentTargetID()
	type tabInfo struct {
		Index   int    `json:"index"`
		URL     string `json:"url"`
		Title   string `json:"title"`
		Current bool   `json:"current"`
	}
	out := make([]tabInfo, 0, len(pages))
	for i, t := range pages {
		out = append(out, tabInfo{
			Index:   i,
			URL:     t.URL,
			Title:   t.Title,
			Current: t.ID != "" && t.ID == currentID,
		})
	}
	data, err := json.Marshal(map[string]any{"tabs": out})
	if err != nil {
		return ActionResult{Action: ActionListTabs, Error: err.Error()}
	}
	return ActionResult{Action: ActionListTabs, Success: true, Data: data}
}

// cdpSwitchTab moves the session to an already-open tab, chosen by index (as reported
// by list_tabs) or by a substring of its URL. It only ever moves BETWEEN tabs the agent
// can already see, so it is not a way around the read-first navigation contract: it
// opens nothing and navigates nowhere.
func (b *Browser) cdpSwitchTab(_ context.Context, action *BrowserAction) ActionResult {
	pages, err := listPageTargets(b.cdpURL(""))
	if err != nil {
		return ActionResult{Action: ActionSwitchTab, Error: err.Error()}
	}
	if len(pages) == 0 {
		return ActionResult{Action: ActionSwitchTab, Error: "no open tabs"}
	}
	target := strings.TrimSpace(action.Target)
	if target == "" {
		return ActionResult{Action: ActionSwitchTab, Error: "browser: switch_tab needs a tab index or a URL substring"}
	}
	var chosen *CdpTarget
	if idx, convErr := strconv.Atoi(target); convErr == nil {
		if idx < 0 || idx >= len(pages) {
			return ActionResult{Action: ActionSwitchTab,
				Error: fmt.Sprintf("browser: no tab at index %d (%d open; call browser_tabs to list them)", idx, len(pages))}
		}
		chosen = &pages[idx]
	} else {
		lower := strings.ToLower(target)
		for i := range pages {
			if strings.Contains(strings.ToLower(pages[i].URL), lower) {
				chosen = &pages[i]
				break
			}
		}
		if chosen == nil {
			return ActionResult{Action: ActionSwitchTab,
				Error: fmt.Sprintf("browser: no open tab whose URL contains %q; call browser_tabs to list them", target)}
		}
	}
	if err := b.attachToTarget(chosen); err != nil {
		return ActionResult{Action: ActionSwitchTab, Error: err.Error()}
	}
	data, _ := json.Marshal(map[string]any{"url": chosen.URL, "title": chosen.Title})
	log.Info().Str("url", chosen.URL).Msg("browser: switched tab")
	return ActionResult{Action: ActionSwitchTab, Success: true, Data: data}
}

// otherTabForSite returns an already-open tab -- other than the one being driven --
// serving the same site as target, or nil if there is none. When the CURRENT tab already
// serves that site it returns nil, so navigating between pages of the same site stays in
// place and cannot ping-pong between tabs.
func (b *Browser) otherTabForSite(target string) *CdpTarget {
	origin := originOf(target)
	if origin == "" || originOf(b.nav.current()) == origin {
		return nil
	}
	pages, err := listPageTargets(b.cdpURL(""))
	if err != nil {
		return nil
	}
	currentID := b.CurrentTargetID()
	for i := range pages {
		// Never hand back the tab we are already driving: attaching to it would swap the session
		// onto itself. The origin guard above uses nav.current(), which goes stale after a redirect,
		// so without this an origin mismatch could select the current target and "switch" nowhere.
		if pages[i].ID != "" && pages[i].ID == currentID {
			continue
		}
		if originOf(pages[i].URL) == origin {
			return &pages[i]
		}
	}
	return nil
}

// cdpCloseTab closes an open tab chosen by index or URL substring, so the agent can
// consolidate duplicate tabs for one site instead of working around them. It refuses to
// close the tab currently being driven: closing the session's own target would drop the
// connection mid-action. Switch first, then close the one left behind.
func (b *Browser) cdpCloseTab(_ context.Context, action *BrowserAction) ActionResult {
	pages, err := listPageTargets(b.cdpURL(""))
	if err != nil {
		return ActionResult{Action: ActionCloseTab, Error: err.Error()}
	}
	chosen, res := pickTab(pages, action.Target, ActionCloseTab)
	if res != nil {
		return *res
	}
	// Identity by TARGET ID. The URL comparison this replaced could not recognise the driven tab
	// after a redirect (nav.current() holds the URL last navigated TO, not where the tab landed),
	// so close_tab could close the session's own target -- killing the websocket while still
	// returning Success, after which every action failed on a dead socket.
	if chosen.ID != "" && chosen.ID == b.CurrentTargetID() {
		return ActionResult{Action: ActionCloseTab,
			Error: "browser: that is the tab you are currently driving; switch to the tab you want to keep first, then close this one"}
	}
	if len(pages) == 1 {
		return ActionResult{Action: ActionCloseTab, Error: "browser: refusing to close the only open tab"}
	}
	if _, err := b.httpGet(b.cdpURL("/json/close/" + chosen.ID)); err != nil {
		return ActionResult{Action: ActionCloseTab, Error: err.Error()}
	}
	log.Info().Str("url", chosen.URL).Msg("browser: closed tab")
	data, _ := json.Marshal(map[string]any{"closed": chosen.URL})
	return ActionResult{Action: ActionCloseTab, Success: true, Data: data}
}

// pickTab resolves a tab by index or URL substring, shared by switch_tab and close_tab so
// both address tabs identically.
func pickTab(pages []CdpTarget, target string, kind ActionKind) (*CdpTarget, *ActionResult) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, &ActionResult{Action: kind, Error: "browser: needs a tab index or a URL substring"}
	}
	if idx, convErr := strconv.Atoi(target); convErr == nil {
		if idx < 0 || idx >= len(pages) {
			return nil, &ActionResult{Action: kind,
				Error: fmt.Sprintf("browser: no tab at index %d (%d open; call browser_tabs to list them)", idx, len(pages))}
		}
		return &pages[idx], nil
	}
	lower := strings.ToLower(target)
	for i := range pages {
		if strings.Contains(strings.ToLower(pages[i].URL), lower) {
			return &pages[i], nil
		}
	}
	return nil, &ActionResult{Action: kind,
		Error: fmt.Sprintf("browser: no open tab whose URL contains %q; call browser_tabs to list them", target)}
}

// setCurrentTargetID records which CDP target the session is attached to.
func (b *Browser) setCurrentTargetID(id string) {
	b.mu.Lock()
	b.currentTargetID = id
	b.mu.Unlock()
}

// CurrentTargetID returns the CDP target the session is driving ("" if unknown).
func (b *Browser) CurrentTargetID() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.currentTargetID
}
