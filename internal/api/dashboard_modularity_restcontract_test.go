// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"os"
	"strings"
	"testing"
)

func TestDashboard_InternalMutationsUseWebSocketControlNotREST(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	forbidden := []string{
		"/api/roster/' + encodeURIComponent(agentKey) + '/model",
		"/api/plugins/catalog/install",
		"/api/skills/catalog/install",
		"/api/skills/catalog/activate",
		"/api/cron/jobs/' + encodeURIComponent",
		"/api/cron/jobs',",
	}
	for _, needle := range forbidden {
		if strings.Contains(content, needle) {
			t.Fatalf("dashboard internal mutation must not call REST path containing %q", needle)
		}
	}
	for _, forbiddenDialog := range []string{"confirm(", "prompt(", "window.confirm", "window.prompt"} {
		if strings.Contains(content, forbiddenDialog) {
			t.Fatalf("dashboard first-party dialogs must not use native browser dialog %q", forbiddenDialog)
		}
	}
	for _, needle := range []string{
		"function requestDashboardConfirmation(message, options)",
		"function requestDashboardInput(message, options)",
		"requestDashboardConfirmation('Remove ' + provName + ' API key from keystore?'",
		"requestUnsafeConfigConfirmation(err).then(function(confirmed)",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard confirmation contract missing %q", needle)
		}
	}
	if strings.Contains(content, "api('/api/skills'),") {
		t.Fatal("installed skills dashboard panel must use skills.snapshot instead of /api/skills")
	}
	if strings.Contains(content, "fetchWithFallback('/api/skills'") {
		t.Fatal("dashboard skills reads must use skills.snapshot instead of /api/skills polling")
	}
	if strings.Contains(content, "api('/api/skills/reload'") {
		t.Fatal("dashboard skills reload must use skills.reload websocket control")
	}
	forbiddenSkillControls := []string{
		"firstPartyControlUnavailable('Skill creation'",
		"firstPartyControlUnavailable('Skill deletion'",
		"firstPartyControlUnavailable('Skill toggle'",
		"firstPartyControlUnavailable('Skill source edit'",
		"Skill activation is moving to the WebSocket control channel",
		"Skill catalog install is not exposed",
	}
	for _, needle := range forbiddenSkillControls {
		if strings.Contains(content, needle) {
			t.Fatalf("dashboard skill control retained unavailable placeholder %q", needle)
		}
	}
	for _, needle := range []string{
		"'skill.catalog.install'",
		"'skill.catalog.activate'",
		"'skill.source.read'",
		"'skill.source.update'",
		"'skill.toggle'",
		"'skill.delete'",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard missing skill websocket control %q", needle)
		}
	}
	forbiddenSubagentControls := []string{
		"firstPartyControlUnavailable(editingName ? 'Sub-agent update' : 'Sub-agent creation')",
		"firstPartyControlUnavailable('Sub-agent toggle')",
		"firstPartyControlUnavailable('Sub-agent deletion')",
	}
	for _, needle := range forbiddenSubagentControls {
		if strings.Contains(content, needle) {
			t.Fatalf("dashboard subagent control retained unavailable placeholder %q", needle)
		}
	}
	for _, needle := range []string{
		"'subagent.create'",
		"'subagent.update'",
		"'subagent.toggle'",
		"'subagent.delete'",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard missing subagent websocket control %q", needle)
		}
	}
	if strings.Contains(content, "api('/api/plugins'") {
		t.Fatal("dashboard plugin reads must use plugins.snapshot instead of /api/plugins polling")
	}
	for _, needle := range []string{
		"catalogData.status",
		"pluginCatalogStatus.state === 'unavailable'",
		"Bundled fallback plugins are shown below.",
		"Catalog refresh requested",
		"App._wsSetPageTopics(['skills', 'plugins'], true);",
		"renderTopicLoadingCard('skills', 'skills catalog')",
		"if (App.page === 'skills') App.navigate('skills');",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard catalog rendering must use explicit catalog status %q", needle)
		}
	}
	if strings.Contains(content, "fetchWithFallback('/api/channels/status'") ||
		strings.Contains(content, "fetchWithFallback('/api/channels/dead-letter'") {
		t.Fatal("dashboard channel reads must use channels.snapshot instead of /api/channels polling")
	}
	if strings.Contains(content, "firstPartyControlUnavailable('Dead-letter replay')") {
		t.Fatal("dashboard dead-letter replay must use websocket control, not unavailable placeholder")
	}
	if !strings.Contains(content, "'dead_letter.replay'") {
		t.Fatal("dashboard missing dead-letter replay websocket control")
	}
	if strings.Contains(content, "if (!channels.length) return '<h3>Integrations</h3>") {
		t.Fatal("dashboard integrations must render dead-letter management even when no channels are configured")
	}
	for _, needle := range []string{
		"firstPartyControlUnavailable('MCP server test')",
		"firstPartyControlUnavailable('MCP tool refresh')",
	} {
		if strings.Contains(content, needle) {
			t.Fatalf("dashboard MCP control retained unavailable placeholder %q", needle)
		}
	}
	for _, needle := range []string{
		"'mcp.server.test'",
		"'mcp.tools.refresh'",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard missing MCP websocket control %q", needle)
		}
	}
	for _, needle := range []string{
		"firstPartyControlUnavailable('Theme install')",
		"firstPartyControlUnavailable('Theme uninstall')",
	} {
		if strings.Contains(content, needle) {
			t.Fatalf("dashboard theme control retained unavailable placeholder %q", needle)
		}
	}
	for _, needle := range []string{
		"'theme.catalog.install'",
		"'theme.catalog.uninstall'",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard missing theme websocket control %q", needle)
		}
	}
	if strings.Contains(content, "fetchWithFallback('/api/wallet/balance'") ||
		strings.Contains(content, "api('/api/wallet/balance'") ||
		strings.Contains(content, "api('/api/wallet/address'") {
		t.Fatal("dashboard wallet reads must use wallet.snapshot instead of /api/wallet polling")
	}
	if strings.Contains(content, "fetchWithFallback('/api/agent/status'") ||
		strings.Contains(content, "fetchWithFallback('/api/health'") ||
		strings.Contains(content, "fetchWithFallback('/api/sessions'") ||
		strings.Contains(content, "fetchWithFallback('/api/workspace/state'") ||
		strings.Contains(content, "fetchWithFallback('/api/breaker/status'") {
		t.Fatal("dashboard overview must use existing websocket snapshots for agent status, health, sessions, workspace, and breakers")
	}
	if strings.Contains(content, "fetchWithFallback('/api/stats/cache'") ||
		strings.Contains(content, "fetchWithFallback('/api/stats/costs'") ||
		strings.Contains(content, "fetchWithFallback('/api/stats/timeseries'") ||
		strings.Contains(content, "fetchWithFallback('/api/stats/throttle'") {
		t.Fatal("dashboard overview must use stats.snapshot instead of /api/stats polling")
	}
	for _, forbidden := range []string{
		"api('/api/stats/memory-analytics'",
		"api('/api/memory/working'",
		"api('/api/memory/semantic",
		"api('/api/memory/episodic'",
		"api('/api/memory/search",
		"api('/api/roster'",
		"api('/api/subagents')",
	} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("dashboard internal read must not call REST path containing %q", forbidden)
		}
	}
	required := []string{
		"roster.model.patch",
		"plugin.catalog.install",
		"_wsControlRequest('plugin.catalog.install'",
		"install unavailable",
		"does not publish a source URL",
		"'memory.snapshot'",
		"_memorySnapshot",
		"'roster.snapshot'",
		"_rosterSnapshot",
		"'subagents.snapshot'",
		"_subagentsSnapshot",
		"'skills.snapshot'",
		"_skillsSnapshot",
		"skills.reload",
		"'plugins.snapshot'",
		"_pluginsSnapshot",
		"'channels.snapshot'",
		"_channelsSnapshot",
		"'wallet.snapshot'",
		"_walletSnapshot",
		"'stats.snapshot'",
		"_wsStatsCache",
		"'breakers.snapshot'",
		"_breakersSnapshot",
		"cron.create",
		"cron.update",
		"cron.delete",
		"cron.run",
		"roster.model.updated",
		"plugin.install.updated",
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard missing websocket/control contract string %q", needle)
		}
	}
}

func TestDashboard_RemainingInternalAPICallsAreExplicitlyValidated(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	validationDoc, err := os.ReadFile("../../docs/testing/dashboard-api-boundary-validation.md")
	if err != nil {
		t.Fatalf("read dashboard API boundary validation doc: %v", err)
	}
	doc := string(validationDoc)
	for _, required := range []string{
		"Validated Migrated Surfaces",
		"Line-By-Line Review Protocol",
		"Event-driven updates are preferred wherever possible",
		"TestDashboard_RemainingInternalAPICallsAreExplicitlyValidated",
	} {
		if !strings.Contains(doc, required) {
			t.Fatalf("dashboard API boundary validation doc missing %q", required)
		}
	}

	allowedInternalGuards := []string{
		"u.pathname.indexOf('/api/') === 0",
		"raw.indexOf('/api/') === 0 || raw.indexOf(BASE + '/api/') === 0",
	}
	allowedNetworkLines := []string{
		"var nativeFetch = window.fetch ? window.fetch.bind(window) : null;",
		"if (nativeFetch) {",
		"return nativeFetch(input, init);",
		"App.ws = new WebSocket(wsUrl);",
	}
	forbidden := []string{"api(", "XMLHttpRequest", "EventSource", "sendBeacon"}

	for lineNo, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") {
			continue
		}
		if strings.Contains(line, "/api/") {
			matched := false
			for _, needle := range allowedInternalGuards {
				if strings.Contains(line, needle) {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("dashboard has first-party internal API dependency at line %d: %s", lineNo+1, trimmed)
			}
		}
		for _, needle := range forbidden {
			if strings.Contains(line, needle) {
				t.Fatalf("dashboard has forbidden transport/helper %q at line %d: %s", needle, lineNo+1, trimmed)
			}
		}
		if strings.Contains(line, "fetch(") || strings.Contains(line, "nativeFetch") || strings.Contains(line, "WebSocket(") {
			matched := false
			for _, needle := range allowedNetworkLines {
				if strings.Contains(line, needle) {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("dashboard has unclassified network/websocket line at line %d: %s", lineNo+1, trimmed)
			}
		}
	}
}

func TestDashboard_MCPCatalogUsesWebSocketControl(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)
	if strings.Contains(content, "mcp-servers.json") {
		t.Fatal("dashboard MCP catalog must not fetch registry JSON directly")
	}
	if !strings.Contains(content, "_wsControlRequest('mcp.catalog.list'") {
		t.Fatal("dashboard MCP catalog must use the websocket control seam")
	}
}

func TestDashboard_InternalAPILoopbackIsRuntimeBlocked(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		"INTERNAL_API_BLOCKED_MESSAGE",
		"window.fetch = function(input, init)",
		"isRoboticusInternalAPIURL(input)",
		"return Promise.reject(new Error(INTERNAL_API_BLOCKED_MESSAGE))",
		"App._connectWs = function()",
		"var wsUrl = proto + '//' + window.location.host + '/ws'",
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard internal API boundary missing runtime blocker %q", needle)
		}
	}
	if strings.Contains(content, "/api/ws-ticket") {
		t.Fatal("dashboard websocket connection must not depend on /api/ws-ticket")
	}
}

func TestDashboard_InternalAPIBlockerHasNoBypassTransport(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	if !strings.Contains(content, "window.fetch = function(input, init)") {
		t.Fatal("dashboard must install the internal API fetch blocker")
	}
	if strings.Contains(content, "function api(path, opts)") || strings.Contains(content, "fetchWithFallback(") {
		t.Fatal("dashboard must not define internal API helper functions")
	}

	if count := strings.Count(content, "nativeFetch("); count != 1 {
		t.Fatalf("dashboard must not bypass the internal API blocker via nativeFetch; found %d nativeFetch calls", count)
	}
	forbiddenBypassTransports := []string{
		"XMLHttpRequest",
		"navigator.sendBeacon",
		"new EventSource",
		"EventSource(",
	}
	for _, needle := range forbiddenBypassTransports {
		if strings.Contains(content, needle) {
			t.Fatalf("dashboard must not bypass the internal API blocker via %q", needle)
		}
	}
}
