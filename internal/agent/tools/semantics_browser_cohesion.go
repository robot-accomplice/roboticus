// Code organization: browser-tool cohesion, split from semantics.go by responsibility (~500-line cap).
package tools

import "strings"

// nativeBrowserWorkingSet is the cohesive native-browser actuation set. A web-interactive task
// cannot proceed with a fragment of it: you must browser_read_page before you can browser_click a
// ref, and browser_navigate alone (no read) forces the model to guess URLs. So whenever ANY native
// browser tool lands on the selected surface, this whole set travels with it, rather than trusting
// the model to hydrate the rest via request_tools (a call weaker local models do not reliably make).
// set_file_input is included so a file-upload form (document attach in the functional-gate apply) uses the right tool
// instead of browser_type typing a path into an <input type=file>, which does not populate it. The
// tab tools travel with the set too: a click that opens a new tab emits a notice instructing the
// model to switch/list/close tabs, so those tools must already be on-surface -- relying on
// request_tools hydration (a call weak local models do not reliably make) left the advertised tab
// tools absent exactly when the flow needed them.
var nativeBrowserWorkingSet = []string{"browser_read_page", toolNameBrowserNavigate, toolNameBrowserClick, toolNameBrowserType, "browser_set_file_input", "browser_tabs", "browser_switch_tab", toolNameBrowserCloseTab}

// nativeBrowserTools is every framework-supplied (non-MCP) browser tool; the presence of any one on
// the surface triggers browser cohesion. Bare names only: the MCP Playwright browser tools
// (namespaced mcp__playwright__browser_*) are an external, optional backend and are not force-cohered.
var nativeBrowserTools = map[string]struct{}{
	toolNameBrowserNavigate: {}, "browser_read_page": {}, "browser_screenshot": {},
	toolNameBrowserClick: {}, toolNameBrowserType: {}, "browser_set_file_input": {}, "browser_evaluate": {},
	"browser_tabs": {}, "browser_switch_tab": {}, toolNameBrowserCloseTab: {},
}

// IsNativeBrowserTool reports whether name is a framework-supplied native browser tool (exact,
// non-MCP name).
func IsNativeBrowserTool(name string) bool {
	_, ok := nativeBrowserTools[strings.ToLower(strings.TrimSpace(name))]
	return ok
}

// BrowserCohesionSet returns the native browser working-set names that must accompany any native
// browser tool already present in selected, minus those already present. It is empty when no native
// browser tool is selected (cohesion does not fire) or the set is already complete. This is how the
// framework delivers the browser as a coherent capability instead of a prunable fragment.
func BrowserCohesionSet(selected []string) []string {
	hasBrowser := false
	present := make(map[string]struct{}, len(selected))
	for _, n := range selected {
		l := strings.ToLower(strings.TrimSpace(n))
		present[l] = struct{}{}
		if IsNativeBrowserTool(l) {
			hasBrowser = true
		}
	}
	if !hasBrowser {
		return nil
	}
	var add []string
	for _, n := range nativeBrowserWorkingSet {
		if _, ok := present[n]; !ok {
			add = append(add, n)
		}
	}
	return add
}
