package api

import (
	"os"
	"strings"
	"testing"
)

// TestDashboard_EveryNavPageHasRenderer verifies that every page listed in the
// nav and pages array has a corresponding renderXxx function. This catches
// pages that were added to the nav but never implemented.
func TestDashboard_EveryNavPageHasRenderer(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")

	// Extract pages from the pages array.
	pagesStart := strings.Index(content, "var pages = [")
	if pagesStart < 0 {
		t.Fatal("pages array not found in dashboard_spa.html")
	}
	pagesEnd := strings.Index(content[pagesStart:], "]")
	if pagesEnd < 0 {
		t.Fatal("pages array not closed")
	}
	pagesStr := content[pagesStart : pagesStart+pagesEnd+1]

	// Extract page names.
	pages := extractQuotedStrings(pagesStr)
	if len(pages) < 10 {
		t.Fatalf("expected at least 10 pages, got %d: %v", len(pages), pages)
	}

	// For each page, verify a renderXxx function exists.
	for _, page := range pages {
		if page == "recommendations" {
			continue // Recommendations may be a sub-tab, not a top-level renderer.
		}
		renderName := "render" + strings.ToUpper(page[:1]) + page[1:]
		if !strings.Contains(content, renderName+":") && !strings.Contains(content, renderName+" ") {
			t.Errorf("page %q listed in nav but no %s function found in dashboard_spa.html", page, renderName)
		}
	}
}

// TestDashboard_EveryNavItemHasDataPage verifies nav items have data-page attributes.
func TestDashboard_EveryNavItemHasDataPage(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")

	// Count data-page attributes in nav links.
	navCount := strings.Count(content, `data-page="`)
	if navCount < 20 { // Desktop + mobile nav = 2x pages.
		t.Errorf("expected at least 20 data-page nav items, got %d", navCount)
	}
}

// TestDashboard_PageCount verifies the dashboard has the expected number of pages.
func TestDashboard_PageCount(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	pages := extractQuotedStrings(content[strings.Index(content, "var pages = ["):])
	// Must have at least 14 pages (matching Rust parity).
	if len(pages) < 14 {
		t.Errorf("dashboard has %d pages, want at least 14", len(pages))
	}
}

func TestDashboard_SchedulerRunControlIsVisible(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	if !strings.Contains(content, `data-cal-run="`) {
		t.Fatal("scheduler has a cron.run handler but does not render a visible run control")
	}
	if !strings.Contains(content, `Run failed: `) {
		t.Fatal("scheduler run failures should be framed as scheduler failures in the UI")
	}
	if !strings.Contains(content, `no model provider is currently available`) {
		t.Fatal("scheduler run no-provider failures should use operator-facing copy")
	}
}

func TestDashboard_SessionSendControlCannotNavigate(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	block := extractDelimitedBlock(t, content, "if (e.target.closest('#btn-send-msg')) {")
	for _, required := range []string{
		"e.preventDefault();",
		"e.stopPropagation();",
		"_wsControlRequest('agent.message.send'",
	} {
		if !strings.Contains(block, required) {
			t.Fatalf("session send control missing non-navigating websocket contract %q", required)
		}
	}
	for _, forbidden := range []string{
		"window.location.hash",
		"App.navigate(",
		"api(",
		"fetch(",
	} {
		if strings.Contains(block, forbidden) {
			t.Fatalf("session send control must not route or bypass websocket control; found %q", forbidden)
		}
	}
}

func TestDashboard_NonStreamingSessionSendUsesThinkingBadge(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	block := extractDelimitedBlock(t, content, "function ensureAssistantPendingBubble() {")
	for _, required := range []string{
		">thinking</span>",
		"pending-response-content",
	} {
		if !strings.Contains(block, required) {
			t.Fatalf("non-streaming session placeholder missing honest thinking-state contract %q", required)
		}
	}
	if strings.Contains(block, ">streaming</span>") {
		t.Fatal("non-streaming agent.message.send placeholder must not claim streaming mode")
	}

	doc, err := os.ReadFile("../../docs/testing/first-party-ui-functionality-audit.md")
	if err != nil {
		t.Fatalf("read first-party UI audit: %v", err)
	}
	if !strings.Contains(string(doc), "final-only sends must show thinking rather than a streaming badge") {
		t.Fatal("first-party UI audit must document the non-streaming session placeholder contract")
	}
}

func TestDashboard_SessionDraftAndThinkingSurviveSnapshotRefresh(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	for _, needle := range []string{
		"_sessionDraftKey",
		"_saveActiveSessionDraft",
		"_restoreActiveSessionDraft",
		"_clearActiveSessionDraft",
		"_renderingSessionSend",
		"if (App.page === 'sessions' && App._activeSession && (App._sendingMessage || App._renderingSessionSend)) return;",
		"document.addEventListener('input', function(e) {",
		"e.target.id === 'session-msg-input'",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard session draft/thinking preservation contract missing %q", needle)
		}
	}

	sendBlock := extractDelimitedBlock(t, content, "if (e.target.closest('#btn-send-msg')) {")
	for _, needle := range []string{
		"App._saveActiveSessionDraft(msg);",
		"App._renderingSessionSend = true;",
		"App._clearActiveSessionDraft();",
		"delete App._renderingSessionSend;",
	} {
		if !strings.Contains(sendBlock, needle) {
			t.Fatalf("session send block must preserve draft/in-flight state; missing %q", needle)
		}
	}

	doc, err := os.ReadFile("../../docs/testing/first-party-ui-functionality-audit.md")
	if err != nil {
		t.Fatalf("read first-party UI audit: %v", err)
	}
	for _, needle := range []string{
		"Unsent active-session drafts are browser presentation state",
		"topic refreshes while a send is in flight must not destroy the optimistic user bubble or thinking state",
	} {
		if !strings.Contains(string(doc), needle) {
			t.Fatalf("first-party UI audit missing session draft preservation rule %q", needle)
		}
	}
}

func TestFirstPartyUIFunctionalityAuditCoversDashboardPages(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)
	pagesStart := strings.Index(content, "var pages = [")
	if pagesStart < 0 {
		t.Fatal("pages array not found in dashboard_spa.html")
	}
	pagesEnd := strings.Index(content[pagesStart:], "]")
	if pagesEnd < 0 {
		t.Fatal("pages array not closed")
	}
	pages := extractQuotedStrings(content[pagesStart : pagesStart+pagesEnd+1])

	auditRaw, err := os.ReadFile("../../docs/testing/first-party-ui-functionality-audit.md")
	if err != nil {
		t.Fatalf("read first-party UI functionality audit: %v", err)
	}
	audit := string(auditRaw)
	for _, required := range []string{
		"Production state is out of scope",
		"isolated profile",
		"isolated config path",
		"isolated database",
		"Web UI",
		"CLI",
		"TUI",
		"`v1.1.0` Release Gate",
	} {
		if !strings.Contains(audit, required) {
			t.Fatalf("first-party UI functionality audit missing required gate text %q", required)
		}
	}
	for _, page := range pages {
		label := map[string]string{
			"efficiency":      "Prompt performance",
			"recommendations": "Recommendations",
			"metrics":         "Observability",
		}[page]
		if label == "" {
			label = page
			if len(label) > 0 {
				label = strings.ToUpper(label[:1]) + label[1:]
			}
		}
		if !strings.Contains(audit, "| Web UI | "+label) {
			t.Fatalf("first-party UI functionality audit does not account for dashboard page %q", page)
		}
	}
}

func TestDashboard_FailOpenSecurityUsesCanonicalFilesystemPath(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	if !strings.Contains(content, `data-settings-path="security.filesystem.deny_on_empty_allowlist"`) {
		t.Fatal("dashboard does not render canonical filesystem fail-open settings path")
	}
	if strings.Contains(content, `data-settings-path="security.deny_on_empty_allowlist"`) {
		t.Fatal("dashboard still renders removed top-level security.deny_on_empty_allowlist path")
	}
	if !strings.Contains(content, "config.raw.update") ||
		!strings.Contains(content, "config.patch") ||
		!strings.Contains(content, "confirm_unsafe") ||
		!strings.Contains(content, "requestUnsafeConfigConfirmation") {
		t.Fatal("dashboard save path does not retry unsafe saves through confirmed websocket config controls")
	}
}

func TestDashboard_AgencyAuthorityPanelContract(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		`data-settings-mode="agency"`,
		`_renderAgencyAuthorityPanel`,
		`data-agency-authority-panel="1"`,
		`type="range" min="0" max="`,
		`data-agency-slider="`,
		`data-agency-number="cloud_token_daily_limit"`,
		`renderDiscreteSlider('Agency Slider', 'agency_level'`,
		`renderDiscreteSlider('Autonomy Slider', 'autonomy_level'`,
		`data-agency-toggle="enabled"`,
		`agency.config.patch`,
		`CONFIRM AGENCY AUTHORITY CHANGE`,
		`agency: true`,
		`authority-bearing runtime controls`,
		`runtime websocket/control channel`,
		`explicit operator confirmation and audit evidence`,
		`data-agency-evaluation-evidence="1"`,
		`Agency Evaluation Evidence`,
		`No agency-specific REST endpoint is used here`,
		`0 blocks agency-initiated cloud inference`,
		`disabled`,
		`conservative`,
		`balanced`,
		`proactive`,
		`aggressive`,
		`always_ask`,
		`ask_for_writes`,
		`ask_for_sensitive_actions`,
		`ask_only_on_policy_escalation`,
		`never_ask_not_recommended`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing agency authority contract string %q", needle)
		}
	}
	if strings.Contains(content, `api('/api/agency`) || strings.Contains(content, `api("/api/agency`) {
		t.Fatal("dashboard must not use agency-specific REST endpoints for authority-bearing controls")
	}
}

func TestDashboard_PageNavigationSubscribesToTopicSnapshots(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")

	required := []string{
		"_wsTopicsForPage",
		"this._wsSetPageTopics(this._wsTopicsForPage(page))",
		"App._wsSetPageTopics(App._wsDesiredTopics && App._wsDesiredTopics.length ? App._wsDesiredTopics : App._wsTopicsForPage(App.page || pageFromHash()), true)",
		"App._wsDesiredTopics = topics.slice();",
		"if (!App.ws || App.ws.readyState !== WebSocket.OPEN)",
		"if (!force && current.length === topics.length && current.every",
		"if (!App._settingsDirty) {\n        App._settingsDraft = null",
		"if (!App._agencyDirty) {\n        App._agencyDraft = null",
		"function renderTopicLoadingCard(topic, label)",
		`data-ws-retry-topic="`,
		`App._wsSetPageTopics(App._wsTopicsForPage(App.page || pageFromHash()), true);`,
		"_renderModelDiscoverySummary",
		"Available model sources",
		"Detected and catalog models remain available through the Add model field.",
		"settings: ['config', 'models', 'media.devices']",
		"skills: ['skills', 'plugins']",
		"agents: ['roster', 'subagents', 'workspace']",
		"metrics: ['stats', 'sessions', 'traces', 'routing', 'breakers']",
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard missing page topic subscription contract %q", needle)
		}
	}
}

func TestDashboard_SettingsModelOrderUsesModelSnapshot(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	for _, needle := range []string{
		"settings: ['config', 'models', 'media.devices']",
		"self._wsSubscribe(self._wsTopicsForPage ? self._wsTopicsForPage('settings') : ['config', 'models', 'media.devices']);",
		"discoveredModels: self._cachedModels || []",
		"if (App.page === 'settings' && App._settingsMode === 'models') App.navigate('settings');",
		"Settings hard-refresh path re-requests the same full topic set as page navigation",
		"Configured order is the active preference list.",
		"Detected and catalog models remain available through the Add model field.",
	} {
		source := content
		if strings.Contains(needle, "hard-refresh") {
			doc, err := os.ReadFile("../../docs/testing/first-party-ui-functionality-audit.md")
			if err != nil {
				t.Fatalf("read first-party UI audit: %v", err)
			}
			source = strings.ReplaceAll(string(doc), "\r\n", "\n")
		}
		if !strings.Contains(source, needle) {
			t.Fatalf("settings model-order page does not use model snapshot evidence %q", needle)
		}
	}
}

func TestDashboard_SettingsRendersMediaDeviceInventoryFromWebsocketTopic(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)
	for _, needle := range []string{
		"'media.devices.snapshot'",
		"App._mediaDevicesSnapshot",
		"data-media-select-path",
		"voice.input_device_id",
		"voice.output_device_id",
		"camera.default_device_id",
		"Runtime Media Devices",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("settings media device inventory missing %q", needle)
		}
	}
	if strings.Contains(content, "/api/media") || strings.Contains(content, "/api/devices") {
		t.Fatal("dashboard media device inventory must not use same-origin REST")
	}
}

func TestDashboard_SessionSendSupportsMediaOverWebsocketControl(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)
	for _, needle := range []string{
		"id=\"session-media-file\"",
		"id=\"btn-session-camera\"",
		"id=\"btn-session-mic\"",
		"navigator.mediaDevices.getUserMedia",
		"App._pendingSessionMedia",
		"media: App._pendingSessionMedia",
		"synthesize_response: wantsAudio",
		"playSessionResponseAudio(response.audio)",
		"_wsControlRequest('agent.message.send'",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard session media websocket contract missing %q", needle)
		}
	}
	if strings.Contains(content, "/api/media") || strings.Contains(content, "/api/voice") || strings.Contains(content, "/api/camera") {
		t.Fatal("dashboard session media must not use same-origin REST")
	}
}

func TestDashboard_SettingsChannelsRenderFullDefaultFieldShapes(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	for _, needle := range []string{
		"var defaultEditableSections = {",
		"channels: {}",
		"draft[sectionName] = Object.assign({}, defaultEditableSections[sectionName]);",
		"var CHANNEL_DEFAULTS = {",
		"telegram: { enabled: false, token_ref: 'TELEGRAM_BOT_TOKEN', allowed_chat_ids: [], poll_timeout_seconds: 60",
		"email: { enabled: false, imap_host: '', imap_port: 993",
		"voice: { enabled: false, stt_backend: 'whisper.cpp', tts_backend: 'system'",
		"var mergeChannelDefaults = function(channel, data) {",
		"typeof fallback === 'string' && fallback !== '' && current === ''",
		"typeof fallback === 'number' && fallback !== 0 && Number(current) === 0",
		"Default fields shown. Saving creates this channel configuration.",
		"<span class=\"badge muted\">not configured</span>",
		"chData = Object.assign({}, CHANNEL_DEFAULTS[ch] || { enabled: false });",
		"chData = mergeChannelDefaults(ch, chData);",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("settings channel default field-shape contract missing %q", needle)
		}
	}
	for _, forbidden := range []string{
		"channel-enable-btn",
		"data-enable-channel",
		"token_env: 'TELEGRAM_BOT_TOKEN'",
	} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("settings channels must not regress to one-button legacy placeholder path containing %q", forbidden)
		}
	}

	docRaw, err := os.ReadFile("../../docs/testing/first-party-ui-functionality-audit.md")
	if err != nil {
		t.Fatalf("read first-party UI audit: %v", err)
	}
	doc := string(docRaw)
	for _, needle := range []string{
		"The form renderer seeds absent editable channel sections before grouping",
		"Channel settings render every known channel subsection with its full editable field shape",
		"Telegram and similar integrations cannot collapse into a one-button placeholder",
	} {
		if !strings.Contains(doc, needle) {
			t.Fatalf("first-party UI audit missing channel settings release-gate contract %q", needle)
		}
	}
}

func TestDashboard_MemoryProducerErrorsRenderAcrossTabs(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	for _, needle := range []string{
		"var snapshotErrors = ['analytics_error', 'working_error', 'episodic_error', 'semantic_error', 'categories_error']",
		"Memory data is degraded:",
		"return snapshotErrorHtml + healthStripHtml + tabButtons + '<div style=\"display:grid;grid-template-columns:minmax(240px,280px) minmax(0,1fr);gap:1rem;align-items:start\">' + semanticNavHtml + contentHtml + '</div>';",
		"return snapshotErrorHtml + healthStripHtml + tabButtons + filterHtml + memFilterBar() + '<div id=\"memory-list\">' + list + '</div>' + memPager();",
		"return snapshotErrorHtml + healthStripHtml + tabButtons + searchHtml + '<div id=\"memory-search-results\"><p style=\"color:var(--muted)\">Enter a query and click Search (example: <code>token budget</code>).</p></div>';",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("memory page does not consistently render producer degradation evidence %q", needle)
		}
	}
}

func TestDashboard_CapacityStateLabelsAreEvidenceBacked(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	for _, needle := range []string{
		"pressureLabel = 'credit exhausted'",
		"pressureLabel = 'not configured'",
		"pressureLabel = 'unavailable'",
		"pressureLabel = 'near limit'",
		"pressureLabel = 'available'",
		"pressureLabel = 'unknown'",
		"No configured capacity or availability signal is available for this provider.",
		"The provider has configured limits and no current capacity pressure.",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard capacity table missing evidence-backed label contract %q", needle)
		}
	}

	capacityStart := strings.Index(content, "var capRows = capNames.map")
	capacityEnd := strings.Index(content, "var selectionRows = modelSelections.map")
	if capacityStart < 0 || capacityEnd < capacityStart {
		t.Fatal("capacity table rendering block not found")
	}
	capacityBlock := content[capacityStart:capacityEnd]
	for _, forbidden := range []string{
		"pressureLabel = 'hot'",
		">hot<",
		"pressureLabel = 'healthy'",
		"esc('healthy')",
	} {
		if strings.Contains(capacityBlock, forbidden) {
			t.Fatalf("dashboard capacity table must not render vague or overclaimed state %q", forbidden)
		}
	}
}

func TestDashboard_HelpIsModalNotRoutedPage(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	for _, needle := range []string{
		`id="sidebar-help-open"`,
		`id="sidebar-help-overlay"`,
		`id="sidebar-help-dialog"`,
		`id="sidebar-help-wiki-link"`,
		`https://github.com/robot-accomplice/roboticus/wiki`,
		`openHelpModal`,
		`closeHelpModal`,
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard help modal missing contract string %q", needle)
		}
	}
	pagesStart := strings.Index(content, "var pages = [")
	if pagesStart < 0 {
		t.Fatal("pages array not found")
	}
	pagesEnd := strings.Index(content[pagesStart:], "]")
	if pagesEnd < 0 {
		t.Fatal("pages array not closed")
	}
	pages := content[pagesStart : pagesStart+pagesEnd+1]
	if strings.Contains(pages, `"help"`) || strings.Contains(pages, `'help'`) {
		t.Fatal("Help must remain a modal trigger, not a routed dashboard page")
	}

	doc, err := os.ReadFile("../../docs/testing/first-party-ui-functionality-audit.md")
	if err != nil {
		t.Fatalf("read first-party UI audit: %v", err)
	}
	for _, needle := range []string{
		"| Web UI | Help modal |",
		"Help is a modal trigger, not a routed page.",
		"/tmp/roboticus-v1.1-web-ui-current-audit.json",
	} {
		if !strings.Contains(string(doc), needle) {
			t.Fatalf("first-party UI audit missing help modal evidence %q", needle)
		}
	}
}

func TestDashboard_HintPreferencePromptDoesNotBlockPageControls(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	for _, needle := range []string{
		".hint-pref-toast",
		".hint-pref-toast .hint-pref-modal",
		"overlay.className = 'hint-pref-toast';",
		`id="sidebar-help-overlay" class="hint-pref-overlay"`,
		`role="dialog" aria-modal="true"`,
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard hint/modal contract missing %q", needle)
		}
	}

	start := strings.Index(content, "function maybePromptHintPreference()")
	if start < 0 {
		t.Fatal("maybePromptHintPreference not found")
	}
	end := strings.Index(content[start:], "try {")
	if end < 0 {
		t.Fatal("maybePromptHintPreference block end not found")
	}
	block := content[start : start+end]
	if strings.Contains(block, "overlay.className = 'hint-pref-overlay';") {
		t.Fatal("startup hint preference prompt must be non-modal so it cannot block page controls")
	}

	doc, err := os.ReadFile("../../docs/testing/first-party-ui-functionality-audit.md")
	if err != nil {
		t.Fatalf("read first-party UI audit: %v", err)
	}
	if !strings.Contains(string(doc), "startup hint preference prompt is non-modal") {
		t.Fatal("first-party UI audit must record the non-blocking startup hint prompt rule")
	}
}

func TestDashboard_TraceDetailUsesSnapshotData(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		"function sessionTraceLabel(session)",
		"function traceSnapshotByTurn(turnId)",
		"if (traceStageList(traces[i]).length > 0) return traces[i];",
		"if (traceStageList(rawTraces[j]).length > 0) return rawTraces[j];",
		"var trace = traceSnapshotByTurn(tId) || {};",
		"var fd = traceSnapshotByTurn(flowTurn) || {};",
		"var trace = traceSnapshotByTurn(turnId) || {};",
		"var label = sessionTraceLabel(s);",
		"_wsControlRequest('turn.detail'",
		"prefers the snapshot projection with parsed stage detail",
		"Trace stage details are missing from this dashboard snapshot.",
		"The runtime persisted this trace with zero stages.",
	}
	for _, needle := range required {
		source := content
		if strings.Contains(needle, "snapshot projection") {
			doc, err := os.ReadFile("../../docs/testing/first-party-ui-functionality-audit.md")
			if err != nil {
				t.Fatalf("read first-party UI audit: %v", err)
			}
			source = string(doc)
		}
		if !strings.Contains(source, needle) {
			t.Fatalf("dashboard missing snapshot-backed trace contract %q", needle)
		}
	}
	forbidden := []string{
		"firstPartyReadFallback('Trace waterfall detail'",
		"firstPartyReadFallback('Trace flow detail'",
		"firstPartyReadFallback('Trace diagnostics detail'",
		"firstPartyReadFallback('Flight recorder detail'",
		"firstPartyReadFallback('Turn context detail'",
		"firstPartyReadFallback('Turn tool detail'",
		"firstPartyReadFallback('Turn tips detail'",
		"firstPartyReadFallback('Turn model-selection detail'",
		"function firstPartyReadFallback",
		"var label = s.nickname || s.channel || truncate(sid, 12);",
	}
	for _, needle := range forbidden {
		if strings.Contains(content, needle) {
			t.Fatalf("dashboard retained blocked trace/session fallback %q", needle)
		}
	}
}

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
	doc, err := os.ReadFile("../../docs/testing/first-party-ui-functionality-audit.md")
	if err != nil {
		t.Fatalf("read first-party UI audit: %v", err)
	}
	if !strings.Contains(string(doc), "dead-letter management must render even when no channel adapter is currently configured") {
		t.Fatal("first-party UI audit must document dead-letter visibility without configured channels")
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

func TestDashboard_ObservabilityNarrativeContract(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		"Macro View",
		"Show Detail",
		"trace-only fallback",
		"Canonical diagnostics were not persisted for turn",
		"Conclusion",
		"Health",
		"Learning",
		"Host Resources",
		"Decision Flow",
		"Hover a flow block for quick evidence",
		"Chronological Timeline",
		"Retried same route",
		"Post-attempt guard",
		"Attempt sequence",
		"Routing passes",
		"post-tool follow-up",
		"Copy turn ID",
		"Request-eligible",
		"Ignored as unproven",
		"Recommendation",
		"Replay suppressions",
		"Replay protection blocked",
		"↻",
		"The first attempt succeeded, but",
		"health-poor",
		"fair aggregate",
		"Aggregate of task, envelope, routing, execution, recovery, learning, host resources, and outcome.",
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing observability narrative contract string %q", needle)
		}
	}
}

func TestDashboard_TableLegibilityContract(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		".table-wrap { overflow-x: auto; border-radius: var(--radius); border: 1px solid var(--border-ghost); background: var(--surface-2); }",
		"tbody td { background: var(--surface-2); }",
		"tbody tr:nth-child(even) td { background: var(--surface); }",
		"tbody tr:hover td { background: var(--surface-3); }",
		".table-wrap table { background: transparent; }",
		`.card:not(.table-wrap):not(table):not(thead):not(tbody):not(tr):not(th):not(td), `,
		`[data-theme="`,
		`:not(.table-wrap):not(table):not(thead):not(tbody):not(tr):not(th):not(td)`,
		`.table-wrap td { background-image: none; }`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing table legibility contract string %q", needle)
		}
	}
}

func TestDashboard_PromptPerformanceTuningContract(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		`data-eff-tab="tuning"`,
		`>Tuning</button>`,
		`if (effTab === 'tuning')`,
		`Quick Optimizations`,
		`Semantic caching is already enabled`,
		`No concrete action returned by analysis`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing prompt performance tuning contract string %q", needle)
		}
	}
}

func TestDashboard_AgentsListLayoutKeepsDescriptionsReadable(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		"grid-template-columns:repeat(auto-fit,minmax(11rem,1fr))",
		"max-width:72ch;white-space:normal;overflow-wrap:anywhere",
		"Roster/list render from shared `agentstate` snapshots",
		"long descriptions remain readable",
	}
	for _, needle := range required {
		source := content
		if strings.Contains(needle, "`agentstate`") || strings.Contains(needle, "long descriptions remain readable") {
			doc, err := os.ReadFile("../../docs/testing/first-party-ui-functionality-audit.md")
			if err != nil {
				t.Fatalf("read first-party UI audit: %v", err)
			}
			source = string(doc)
		}
		if !strings.Contains(source, needle) {
			t.Fatalf("dashboard agents list layout contract missing %q", needle)
		}
	}

	if strings.Contains(content, "Ability to manage risk in trading by implementing strategies to protect investments.</div>") {
		t.Fatal("dashboard must not pin subagent descriptions to screenshot-specific literal content")
	}
}

func TestDashboard_SubagentModalSurvivesTopicRefresh(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	for _, needle := range []string{
		"_subagentModalOpen: false",
		"App._subagentModalOpen = true",
		"App._subagentModalOpen = false",
		"App.page === 'agents' && !App._subagentModalOpen",
		"App._agentsTab === 'list' && !App._subagentModalOpen",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard subagent modal refresh guard missing %q", needle)
		}
	}

	doc, err := os.ReadFile("../../docs/testing/first-party-ui-functionality-audit.md")
	if err != nil {
		t.Fatalf("read first-party UI audit: %v", err)
	}
	if !strings.Contains(string(doc), "Subagent mutation modals must not be destroyed by topic refreshes") {
		t.Fatal("first-party UI audit must document the subagent modal refresh contract")
	}
}

func TestDashboard_PromptPerformanceResourceEvidenceContract(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		`App._wsStatsCache && App._wsStatsCache.exercise_runs`,
		`App._wsStatsCache && App._wsStatsCache.exercise_scorecard`,
		`Baseline Resource Evidence`,
		`renderBaselineResourceEvidence`,
		`Start host resources`,
		`End host resources`,
		`Start model state`,
		`End model state`,
		`Ollama RSS`,
		`Roboticus RSS`,
		`VRAM`,
		`Prompt-level snapshots are retained for RCA/rescore evidence`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing prompt performance resource evidence contract string %q", needle)
		}
	}
}

func TestDashboard_PromptPerformanceRefreshesStatsOnModelEvents(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	for _, needle := range []string{
		"event.type === 'model_selection' || event.type === 'model_shift'",
		"'stats.changed': function()",
		"App._wsStatsCache = null;",
		"App._routingSnapshot = null;",
		"App._wsSubscribe(['stats', 'routing']);",
		"if (App.page === 'overview' || App.page === 'efficiency' || App.page === 'wallet') App._wsSubscribe(['stats']);",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard prompt performance model-event refresh contract missing %q", needle)
		}
	}

	doc, err := os.ReadFile("../../docs/testing/dashboard-api-boundary-validation.md")
	if err != nil {
		t.Fatalf("read dashboard API boundary validation doc: %v", err)
	}
	if !strings.Contains(string(doc), "Model-selection and model-shift events must invalidate cached stats/routing snapshots") {
		t.Fatal("dashboard API boundary validation must document prompt-performance model-event refresh behavior")
	}
}

func TestDashboard_WorkspaceOrchestratorShelterContract(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	if strings.Count(content, `!== 'orchestrator'`) < 3 {
		t.Fatal("workspace shelter logic must exclude orchestrators from idle-agent hiding and badge counts")
	}
	required := []string{
		`stateKey === 'sleeping' ? 'sleeping'`,
		`var isSleeping = isAgent && String(bot.state || '').toLowerCase() === 'sleeping'`,
		`ctx.fillText('Z'`,
		`eyeY - 1`,
		`App._wsSubscribe(['workspace']);`,
		`'workspace.snapshot': function(data)`,
		`data-agents-tab="workspace">Workspace</button>`,
		`agents-workspace-tab`,
		`content.style.padding = '1.5rem'`,
		`hash === 'workspace'`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing sleeping orchestrator contract string %q", needle)
		}
	}
	if strings.Contains(content, `renderWorkspace: function() {
      return api('/api/workspace/state')`) {
		t.Fatal("workspace render must be websocket-driven, not direct API-driven")
	}
	if strings.Contains(content, `workspaceCanvasActive ? '0 0 0 0'`) {
		t.Fatal("workspace tab must preserve the normal Agents content padding")
	}
}

func TestDashboard_SessionsOwnContextTab(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		`data-sessions-tab="list">List</button>`,
		`data-sessions-tab="context">Context</button>`,
		`hash === 'context'`,
		`App._sessionsTab = 'context'`,
		`var sessions = data.sessions || [];`,
		`(s.turn_count || 0) > 0`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing sessions/context contract string %q", needle)
		}
	}
	if strings.Contains(content, `href="#context" data-page="context"`) {
		t.Fatal("Context must not be exposed as a top-level dashboard navigation item")
	}
}

func TestDashboard_SessionTerminalFailuresRenderAsFinalFrameworkErrors(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		`data-session-empty-prompt="1"`,
		`thread.querySelector('[data-session-empty-prompt="1"]')`,
		`framework error`,
		`if (asstBubble) setHtml(asstBubble, errorHtml);`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing terminal-failure rendering contract string %q", needle)
		}
	}
	if strings.Contains(content, `if (contentEl) setHtml(contentEl, '<em style="color:var(--error)">' + esc(errMsg2) + '</em>');`) {
		t.Fatal("terminal websocket-control failures must not leave assistant bubble in streaming state")
	}
}

func TestDashboard_ContextFootprintGraphContract(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		`function renderContextFootprint(ctx, compact)`,
		`REQUEST CONTEXT FOOTPRINT`,
		`ctx-k-tools`,
		`.ctx-turn-detail .ctx-bar`,
		`ctx-k-current_user`,
		`ctx-k-unused`,
		`data-footprint-target`,
		`ctx-footprint-shell`,
		`ctx-bar ctx-bar-vertical`,
		`ctx-footprint-pane`,
		`ctx-slice-label`,
		`ctx-detail-metric`,
		`ctx-footprint-detail`,
		`ctx-footprint-detail-bar`,
		`ctx-footprint-detail-segment`,
		`plainTooltipText`,
		`seg.details`,
		`zero-slice`,
		`ctx-slice-compact`,
		`ctx-slice-tiny`,
		`data-slice-label`,
		`style="flex-basis:' + displayPct + '%;color:var(--text)"`,
		`detailHint = details.length > 0 ? ' · ' + details.length + ' items' : ''`,
		`tokens.toLocaleString() + ' tokens</span>'`,
		`omittedTokens = omittedDetails.reduce`,
		`detailTotal = visibleDetails.reduce`,
		`classList.toggle('active', el === ctxSegment)`,
		`No item-level details recorded for this segment.`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing context footprint graph contract string %q", needle)
		}
	}
}

func TestDashboard_ContextSessionInventoryContract(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		`var turnCount = s.turn_count || 0;`,
		`var messageCount = s.message_count || 0;`,
		`var traceCount = s.trace_count || 0;`,
		`var snapshotCount = s.snapshot_count || 0;`,
		`var evidence = traceCount + ' traces / ' + snapshotCount + ' snapshots';`,
		`var latest = s.last_activity_at || s.updated_at || s.created_at || '';`,
		`<th>Volume</th><th>Evidence</th><th>Tokens</th><th>Cost</th><th>Latest Activity</th>`,
		`+ turnCount + ' turns</span>`,
		`+ messageCount + ' msgs</span>`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing context session inventory contract string %q", needle)
		}
	}
}

func TestDashboard_TurnAnalyzeUsesContextTurnIDContract(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		`data-analyze-turn="' + esc(self._ctxActiveTurn.id) + '"`,
		`App._wsControlRequest('turn.analyze'`,
		`toast(err.message || 'Analysis failed')`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing turn analyze ID contract string %q", needle)
		}
	}
}

func TestDashboard_TurnAnalyzeDoesNotUseRESTUntilWebSocketControlExists(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		`var analyzeBtn = e.target.closest('[data-analyze-turn]');`,
		`analyzeBtn.disabled = true; analyzeBtn.textContent = 'Analyzing\u2026';`,
		`App._wsControlRequest('turn.analyze'`,
		`analyzeBtn.textContent = 'Analyze with AI'; analyzeBtn.disabled = false;`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing turn analysis disabled-control contract string %q", needle)
		}
	}
	if strings.Contains(content, `/api/turns/`) || strings.Contains(content, `'/analyze'`) {
		t.Fatal("dashboard turn analysis must not call first-party REST")
	}
}

func TestDashboard_TurnFeedbackUsesWebSocketControl(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	for _, blocked := range []string{
		`firstPartyControlUnavailable('Turn feedback')`,
		`firstPartyControlUnavailable('Turn feedback comment')`,
	} {
		if strings.Contains(content, blocked) {
			t.Fatalf("dashboard retained blocked turn feedback placeholder %q", blocked)
		}
	}
	if count := strings.Count(content, `App._wsControlRequest('turn.feedback'`); count < 2 {
		t.Fatalf("dashboard turn feedback websocket control count = %d, want at least 2", count)
	}
}

func TestDashboard_DeepRecommendationsUsesWebSocketControl(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	if strings.Contains(content, `firstPartyControlUnavailable('Deep recommendations analysis')`) {
		t.Fatal("dashboard retained blocked deep recommendations placeholder")
	}
	for _, needle := range []string{
		`id="btn-deep-analysis"`,
		`App._wsControlRequest('recommendations.generate'`,
		`id="deep-analysis-result"`,
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard missing deep recommendations websocket contract %q", needle)
		}
	}
}

func TestDashboard_RevenueServiceTasksUseWebSocketControl(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	if strings.Contains(content, `firstPartyControlUnavailable('Revenue service task')`) {
		t.Fatal("dashboard retained blocked revenue service task placeholder")
	}
	for _, needle := range []string{
		`data-service-request-id`,
		`App._wsControlRequest('service_task.transition'`,
		`statusByAction`,
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard missing revenue service task websocket contract %q", needle)
		}
	}
}

func TestDashboard_ModelSelectionForensicsSkipsBlankCandidateRows(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		`function hasModelSelectionCandidateEvidence(c)`,
		`var candidateRows = candidates.filter(function(c)`,
		`return hasModelSelectionCandidateEvidence(c);`,
		`candidate !== '' && source !== '' && reason !== '' && hasProviderEvidence && hasBreakerEvidence && hasUsableEvidence`,
		`Candidate count was captured (`,
		`No candidate-level routing evidence was captured for this turn.`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing routing-forensics empty-state contract string %q", needle)
		}
	}
}

func TestDashboard_RuntimeVersionVisibleInHeaderAndFooter(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	required := []string{
		`<div class="sidebar-footer">v<span id="version">&mdash;</span></div>`,
		`<span>v<span id="runtime-version">&mdash;</span></span>`,
		`var runtimeVersion = document.getElementById('runtime-version');`,
		`if (runtimeVersion) runtimeVersion.textContent = healthData.version || agent.version || 'unknown';`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard_spa.html missing runtime version chrome contract string %q", needle)
		}
	}
}

func extractQuotedStrings(s string) []string {
	var result []string
	for {
		start := strings.Index(s, "'")
		if start < 0 {
			break
		}
		end := strings.Index(s[start+1:], "'")
		if end < 0 {
			break
		}
		result = append(result, s[start+1:start+1+end])
		s = s[start+1+end+1:]
	}
	return result
}

func extractDelimitedBlock(t *testing.T, content, marker string) string {
	t.Helper()
	start := strings.Index(content, marker)
	if start < 0 {
		t.Fatalf("marker %q not found", marker)
	}
	open := strings.Index(content[start:], "{")
	if open < 0 {
		t.Fatalf("marker %q has no opening brace", marker)
	}
	i := start + open
	depth := 0
	for ; i < len(content); i++ {
		switch content[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return content[start : i+1]
			}
		}
	}
	t.Fatalf("marker %q block is not closed", marker)
	return ""
}
