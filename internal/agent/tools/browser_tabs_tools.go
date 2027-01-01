// Code organization: browser TAB tools (list / switch / close), split from
// browser_native.go (~500-line cap). Tab awareness is its own responsibility:
// knowing which page you are driving, and moving between sites, is distinct from
// acting on the page in front of you.
package tools

import (
	"context"
	"encoding/json"

	"roboticus/internal/browser"
)

// --- browser_tabs / browser_switch_tab (tab awareness) ---------------------------
//
// Following a click into a new tab moves the session implicitly. Without these two the
// agent cannot see that a second tab exists, cannot tell which one it is driving, and
// cannot get back -- so a workflow spanning two sites (apply on one portal, file the
// record on another) reasons about a page it is not on.

type BrowserTabsTool struct{}

func (t *BrowserTabsTool) Name() string { return "browser_tabs" }
func (t *BrowserTabsTool) Description() string {
	return "List the browser's open tabs with their index, URL and title, marking which one you are currently driving. Use it whenever you are unsure which page you are on, or after a click may have opened a new tab.\n\nWorking across several sites: keep ONE tab per site and switch between them with browser_switch_tab. That is both cheaper and safer than driving a single tab back and forth -- each site keeps its own page position, form state and scroll, and you avoid reloading a site every time you return to it. Do not try to hold a page's content in your head across a switch: when you switch away, that page's text and element refs are dropped from your context on purpose, because they are re-derivable. Just call browser_read_page again when you come back.\n\nSeveral tabs may be open for the SAME site: that is normal and workable -- identify the one showing the page you need by its URL and title and switch to it, rather than treating it as broken or navigating a fresh copy. browser_close_tab consolidates the extras."
}
func (t *BrowserTabsTool) Risk() RiskLevel { return RiskCaution }
func (t *BrowserTabsTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (t *BrowserTabsTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionListTabs})
	if early != nil {
		return early, nil
	}
	out, meta, _ := scrubBrowserData(res.Data)
	return &Result{Output: out, Metadata: meta, Source: "builtin"}, nil
}

type BrowserSwitchTabTool struct{}

func (t *BrowserSwitchTabTool) Name() string { return "browser_switch_tab" }
func (t *BrowserSwitchTabTool) Description() string {
	return "Switch to an already-open browser tab, by its index from browser_tabs or by a substring of its URL. Only moves between tabs that are already open; it does not navigate anywhere. Prefer this over browser_navigate when the site you want is already open: navigating leaves you with two tabs on one site and its state split between them. If several tabs share a site, choose by the URL path and title that match the page you need. Read the page again after switching -- element refs belong to the page they came from."
}
func (t *BrowserSwitchTabTool) Risk() RiskLevel { return RiskCaution }
func (t *BrowserSwitchTabTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"target":{"type":"string","description":"Tab index from browser_tabs (e.g. \"1\"), or a substring of the tab's URL (e.g. \"example-filing.test\")."}},"required":["target"]}`)
}
func (t *BrowserSwitchTabTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		Target string `json:"target"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return &Result{Output: "Invalid parameters: " + err.Error(), Source: "builtin", Outcome: OutcomeFailed}, nil
	}
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionSwitchTab, Target: p.Target})
	if early != nil {
		return early, nil
	}
	out, meta, _ := scrubBrowserData(res.Data)
	return &Result{Output: "Switched tab. " + out, Metadata: meta, Source: "builtin"}, nil
}

type BrowserCloseTabTool struct{}

func (t *BrowserCloseTabTool) Name() string { return toolNameBrowserCloseTab }
func (t *BrowserCloseTabTool) Description() string {
	return "Close an open browser tab, by its index from browser_tabs or a substring of its URL. Use it to consolidate when the same site is open in more than one tab, so you are not tracking two copies of it. You cannot close the tab you are currently driving: switch to the tab you want to keep first, then close the other."
}
func (t *BrowserCloseTabTool) Risk() RiskLevel { return RiskCaution }
func (t *BrowserCloseTabTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"target":{"type":"string","description":"Tab index from browser_tabs (e.g. \"1\"), or a substring of the tab's URL."}},"required":["target"]}`)
}
func (t *BrowserCloseTabTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		Target string `json:"target"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return &Result{Output: "Invalid parameters: " + err.Error(), Source: "builtin", Outcome: OutcomeFailed}, nil
	}
	res, early := runBrowserAction(ctx, tctx, &browser.BrowserAction{Kind: browser.ActionCloseTab, Target: p.Target})
	if early != nil {
		return early, nil
	}
	out, meta, _ := scrubBrowserData(res.Data)
	return &Result{Output: "Closed tab. " + out, Metadata: meta, Source: "builtin"}, nil
}
