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
	b.nav.setCurrent(t.URL)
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
	current := b.nav.current()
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
			Current: NormalizeURL(t.URL) == current,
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
	// Refs belong to the page that was read; after a switch they describe another page.
	b.nav.markActuated()
	data, _ := json.Marshal(map[string]any{"url": chosen.URL, "title": chosen.Title})
	log.Info().Str("url", chosen.URL).Msg("browser: switched tab")
	return ActionResult{Action: ActionSwitchTab, Success: true, Data: data}
}
