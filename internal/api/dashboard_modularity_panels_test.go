// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"os"
	"strings"
	"testing"
)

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
		"agents: ['roster', 'subagents', 'workspace', 'config']",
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
		// The model-order editor moved from Settings to the Models page (C2:
		// "retire Settings -> Model Order"); the routing-chain add field still
		// sources its known-model options from the cached model snapshot rather
		// than a blocking fetch. Same intent as the retired Settings editor's
		// "discoveredModels: self._cachedModels || []".
		"var knownOpts = (self._cachedModels || []).map(function(p) { return '<option value=\"' + esc(p.name || '') + '\">'; }).join('');",
		"if (App.page === 'settings' && App._settingsMode === 'models') App.navigate('settings');",
		"Configured order is the active preference list.",
		"Detected and catalog models remain available through the Add model field.",
	} {
		if !strings.Contains(content, needle) {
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

// The channel config editor moved from Settings to the Integrations page (operator
// IA: all channel configuration lives under Integrations, alongside live health).
// The full default field-shape contract below is unchanged by the move — these are
// content-presence checks on the channel editor, not page-location checks — so the
// intent (a rich default-field editor, never a legacy one-button placeholder) is
// preserved; only its home changed.
func TestDashboard_IntegrationsChannelsRenderFullDefaultFieldShapes(t *testing.T) {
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
		// Channel not-configured marker is now emitted via the shared
		// statusBadgeHTML('neutral', 'not configured') helper, which renders
		// a "badge neutral" span (was a hardcoded "badge muted" span). Same
		// intent: a configured channel shows enabled/disabled, an unconfigured
		// one shows the not-configured marker.
		"statusBadgeHTML('neutral', 'not configured')",
		"chData = Object.assign({}, CHANNEL_DEFAULTS[ch] || { enabled: false });",
		"chData = mergeChannelDefaults(ch, chData);",
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("integrations channel default field-shape contract missing %q", needle)
		}
	}
	for _, forbidden := range []string{
		"channel-enable-btn",
		"data-enable-channel",
		"token_env: 'TELEGRAM_BOT_TOKEN'",
	} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("integrations channels must not regress to one-button legacy placeholder path containing %q", forbidden)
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
}

func TestDashboard_HintPreferencePromptDoesNotBlockPageControls(t *testing.T) {
	data, err := os.ReadFile("dashboard_spa.html")
	if err != nil {
		t.Skipf("dashboard_spa.html not found: %v", err)
	}
	content := string(data)

	for _, needle := range []string{
		// Startup hint prompt is now rendered in-flow into #hint-pref-slot as a
		// .hint-pref-inline element (remediation B2), replacing the old fixed
		// corner .hint-pref-toast. The in-flow prompt sits between header and
		// content so it can never occlude a control or table row.
		".hint-pref-inline",
		`<div id="hint-pref-slot"></div>`,
		"slot.innerHTML = '<div class=\"hint-pref-inline\">'",
		// The sidebar Help modal (a separate, deliberate dialog) still uses the
		// overlay/modal styling and ARIA dialog semantics.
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
	// The startup prompt must never be a full-screen overlay/modal that blocks
	// page controls. It renders in-flow into the slot instead.
	if strings.Contains(block, "hint-pref-overlay") || strings.Contains(block, "hint-pref-toast") {
		t.Fatal("startup hint preference prompt must render in-flow (slot), never as a fixed overlay/toast that can block page controls")
	}
	if !strings.Contains(block, "getElementById('hint-pref-slot')") {
		t.Fatal("startup hint preference prompt must render into the in-flow #hint-pref-slot")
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
		// Trace detail opens snapshot-backed data on row click: the inline
		// waterfall handler (tId) and the flow-view handler (flowTurn) both pull
		// from traceSnapshotByTurn, never a REST fallback. The same-day
		// Observability rebuild (F1-F4, commit 494c4d15) folded the old
		// dedicated detail handler (which used a `turnId` local) into this inline
		// waterfall, so that third call site no longer exists.
		"var trace = traceSnapshotByTurn(tId) || {};",
		"var fd = traceSnapshotByTurn(flowTurn) || {};",
		"var label = sessionTraceLabel(s);",
		"_wsControlRequest('turn.detail'",
		"Trace stage details are missing from this dashboard snapshot.",
		"The runtime persisted this trace with zero stages.",
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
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
