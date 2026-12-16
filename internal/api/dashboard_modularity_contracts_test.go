// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestDashboard_ObservabilityNarrativeContract(t *testing.T) {
	content := dashboardSource(t)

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
			t.Errorf("dashboard missing observability narrative contract string %q", needle)
		}
	}
}

func TestDashboard_TableLegibilityContract(t *testing.T) {
	content := dashboardSource(t)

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
			t.Errorf("dashboard missing table legibility contract string %q", needle)
		}
	}
}

// RETIRED (C3): the Prompt Performance page (and its Tuning tab) was retired and
// its content folded into Observability (advisories/telemetry) and Models (grades
// → Comparison, metascore weights → Routing). The renderEfficiency renderer and
// effTab/eff-tab/Tuning markers no longer exist, so TestDashboard_PromptPerformanceTuningContract
// was deleted as a retired-feature contract.

func TestDashboard_AgentsListLayoutKeepsDescriptionsReadable(t *testing.T) {
	content := dashboardSource(t)

	required := []string{
		"grid-template-columns:repeat(auto-fit,minmax(11rem,1fr))",
		"max-width:72ch;white-space:normal;overflow-wrap:anywhere",
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard agents list layout contract missing %q", needle)
		}
	}

	if strings.Contains(content, "Ability to manage risk in trading by implementing strategies to protect investments.</div>") {
		t.Fatal("dashboard must not pin subagent descriptions to screenshot-specific literal content")
	}
}

func TestDashboard_SubagentModalSurvivesTopicRefresh(t *testing.T) {
	content := dashboardSource(t)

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
}

// RETIRED (C3): the Prompt Performance page's Baseline Resource Evidence panel was
// retired with the page. Its websocket evidence (App._wsStatsCache.exercise_runs /
// exercise_scorecard) is gone and renderBaselineResourceEvidence is now an orphaned
// (uncalled) function pending cleanup, so TestDashboard_PromptPerformanceResourceEvidenceContract
// was deleted as a retired-feature contract.

// Guards live behavior: model-selection / model-shift events must invalidate the
// cached stats + routing snapshots and re-subscribe so stats-bearing pages refresh.
// (Originally a Prompt Performance contract; that page was retired in C3 so the
// 'efficiency' page was dropped from the stats re-subscribe set, but the
// invalidation behavior itself is unchanged and still applies to overview/wallet.)
func TestDashboard_PromptPerformanceRefreshesStatsOnModelEvents(t *testing.T) {
	content := dashboardSource(t)

	for _, needle := range []string{
		"event.type === 'model_selection' || event.type === 'model_shift'",
		"'stats.changed': function()",
		"App._wsStatsCache = null;",
		"App._routingSnapshot = null;",
		"App._wsSubscribe(['stats', 'routing']);",
		"if (App.page === 'overview' || App.page === 'wallet') App._wsSubscribe(['stats']);",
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
	content := dashboardSource(t)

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
			t.Errorf("dashboard missing sleeping orchestrator contract string %q", needle)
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
	content := dashboardSource(t)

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
			t.Errorf("dashboard missing sessions/context contract string %q", needle)
		}
	}
	if strings.Contains(content, `href="#context" data-page="context"`) {
		t.Fatal("Context must not be exposed as a top-level dashboard navigation item")
	}
}

func TestDashboard_SessionTerminalFailuresRenderAsFinalFrameworkErrors(t *testing.T) {
	content := dashboardSource(t)

	required := []string{
		`data-session-empty-prompt="1"`,
		`thread.querySelector('[data-session-empty-prompt="1"]')`,
		`framework error`,
		`if (asstBubble) setHtml(asstBubble, errorHtml);`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard missing terminal-failure rendering contract string %q", needle)
		}
	}
	if strings.Contains(content, `if (contentEl) setHtml(contentEl, '<em style="color:var(--error)">' + esc(errMsg2) + '</em>');`) {
		t.Fatal("terminal websocket-control failures must not leave assistant bubble in streaming state")
	}
}

func TestDashboard_ContextFootprintGraphContract(t *testing.T) {
	content := dashboardSource(t)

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
			t.Errorf("dashboard missing context footprint graph contract string %q", needle)
		}
	}
}

func TestDashboard_ContextSessionInventoryContract(t *testing.T) {
	content := dashboardSource(t)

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
			t.Errorf("dashboard missing context session inventory contract string %q", needle)
		}
	}
}

func TestDashboard_TurnAnalyzeUsesContextTurnIDContract(t *testing.T) {
	content := dashboardSource(t)

	required := []string{
		`data-analyze-turn="' + esc(self._ctxActiveTurn.id) + '"`,
		`App._wsControlRequest('turn.analyze'`,
		`toast(err.message || 'Analysis failed')`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard missing turn analyze ID contract string %q", needle)
		}
	}
}

func TestDashboard_TurnAnalyzeDoesNotUseRESTUntilWebSocketControlExists(t *testing.T) {
	content := dashboardSource(t)

	required := []string{
		`var analyzeBtn = e.target.closest('[data-analyze-turn]');`,
		`analyzeBtn.disabled = true; analyzeBtn.textContent = 'Analyzing\u2026';`,
		`App._wsControlRequest('turn.analyze'`,
		`analyzeBtn.textContent = 'Analyze with AI'; analyzeBtn.disabled = false;`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard missing turn analysis disabled-control contract string %q", needle)
		}
	}
	if strings.Contains(content, `/api/turns/`) || strings.Contains(content, `'/analyze'`) {
		t.Fatal("dashboard turn analysis must not call first-party REST")
	}
}

func TestDashboard_TurnFeedbackUsesWebSocketControl(t *testing.T) {
	content := dashboardSource(t)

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

// The standalone "deep recommendations" page UI (id="btn-deep-analysis" /
// id="deep-analysis-result") was retired in C3: Prompt Performance folded into
// Observability. The recommendations.generate websocket control survived and is
// now driven by the Observability "Generate analysis" advisories button
// (data-perf-gen-advisories). This test still guards the surviving intent: that
// advisory/recommendation generation uses the first-party websocket control and
// is never gated behind a blocked placeholder.
func TestDashboard_DeepRecommendationsUsesWebSocketControl(t *testing.T) {
	content := dashboardSource(t)

	if strings.Contains(content, `firstPartyControlUnavailable('Deep recommendations analysis')`) {
		t.Fatal("dashboard retained blocked deep recommendations placeholder")
	}
	for _, needle := range []string{
		`data-perf-gen-advisories`,
		`App._wsControlRequest('recommendations.generate'`,
	} {
		if !strings.Contains(content, needle) {
			t.Fatalf("dashboard missing recommendations-generation websocket contract %q", needle)
		}
	}
}

func TestDashboard_RevenueServiceTasksUseWebSocketControl(t *testing.T) {
	content := dashboardSource(t)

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
	content := dashboardSource(t)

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
			t.Errorf("dashboard missing routing-forensics empty-state contract string %q", needle)
		}
	}
}

func TestDashboard_RuntimeVersionVisibleInHeaderAndFooter(t *testing.T) {
	content := dashboardSource(t)

	required := []string{
		`<div class="sidebar-footer">v<span id="version">&mdash;</span></div>`,
		`<span>v<span id="runtime-version">&mdash;</span></span>`,
		`var runtimeVersion = document.getElementById('runtime-version');`,
		`if (runtimeVersion) runtimeVersion.textContent = healthData.version || agent.version || 'unknown';`,
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard missing runtime version chrome contract string %q", needle)
		}
	}
}

// The dashboard CSP is `script-src 'self' 'nonce-...'` with no 'unsafe-inline', so the browser
// silently blocks every inline event-handler attribute. Nine of them shipped and none ran:
// "Apply to runtime" could never open its confirmation, and the agency phrase check never
// reported a match. Handlers belong in the delegated listeners.
func TestDashboard_NoInlineEventHandlers(t *testing.T) {
	content := dashboardSource(t)
	attr := regexp.MustCompile(`\son[a-z]+=(?:"|\\')`)
	if locs := attr.FindAllStringIndex(content, -1); len(locs) > 0 {
		var found []string
		for _, l := range locs {
			line := 1 + strings.Count(content[:l[0]], "\n")
			found = append(found, fmt.Sprintf("line %d: %s", line, content[l[0]:l[1]]))
		}
		t.Fatalf("inline event handlers are blocked by the dashboard CSP; use a delegated listener:\n%s",
			strings.Join(found, "\n"))
	}
}

// A snapshot arrives in the background, while the operator may be reading or typing. navigate()
// swaps the page for a loading skeleton and rebuilds it, which dropped scroll position, open
// <details> and the text being typed. Snapshot handlers repaint with App.refresh, which keeps
// all three and waits while a field it cannot restore has focus.
func TestDashboard_SnapshotHandlersRefreshNotNavigate(t *testing.T) {
	content := dashboardSource(t)
	start := strings.Index(content, "'agent.status.snapshot': function")
	end := strings.Index(content, "'workspace.changed': function")
	if start < 0 || end <= start {
		t.Fatal("snapshot handler block not found; update the anchors")
	}
	if strings.Contains(content[start:end], "App.navigate(") {
		t.Fatal("a snapshot handler calls App.navigate; use App.refresh for background repaints")
	}
	if !strings.Contains(content, "App.refresh('overview');\n    if ((App._metricsTab") {
		t.Fatal("the stats snapshot must repaint Overview; it only cached the data and left Overview at zero")
	}
}

// A tag with the same attribute twice keeps the first and drops the second. The p95 latency
// cell carried two style attributes, so its error colour above 2800 ms never showed.
func TestDashboard_NoDuplicateAttributes(t *testing.T) {
	content := dashboardSource(t)
	tag := regexp.MustCompile(`<[a-zA-Z][a-zA-Z0-9-]*\s[^<>]*`)
	attr := regexp.MustCompile(`\s(style|class|id)="`)
	for _, loc := range tag.FindAllStringIndex(content, -1) {
		seen := map[string]bool{}
		for _, m := range attr.FindAllStringSubmatch(content[loc[0]:loc[1]], -1) {
			if seen[m[1]] {
				line := 1 + strings.Count(content[:loc[0]], "\n")
				t.Errorf("line %d: tag repeats %s=; the browser ignores the second", line, m[1])
			}
			seen[m[1]] = true
		}
	}
}

// Send must be disabled while there is nothing to send. An enabled Send on an empty box did
// nothing when clicked, which reads as a broken button; unlocking after a reply re-enabled it
// unconditionally.
func TestDashboard_SendDisabledWhenEmpty(t *testing.T) {
	content := dashboardSource(t)
	for _, needle := range []string{
		"function syncSendEnabled()",
		"App._saveActiveSessionDraft(e.target.value || '');\n    syncSendEnabled();",
	} {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard missing %q", needle)
		}
	}
	// App is a local of the page script, never a window property: a window.App guard is
	// always true, so the helper returned before doing anything (Send never enabled, media
	// chips never drawn).
	if strings.Contains(content, "window.App") {
		t.Error("dashboard guards on window.App; App is script-local, use typeof App")
	}
	if strings.Contains(content, "sendBtn.disabled = false") {
		t.Error("Send is re-enabled without checking for content; use syncSendEnabled()")
	}
}

// Accessibility contracts (WCAG AA). Each needle is the mechanism, not a style detail:
// the themed select must announce itself as a combobox with a listbox of options, motion
// must stop when the operating system asks, and the job modal must close on Escape.
func TestDashboard_AccessibilityContracts(t *testing.T) {
	content := dashboardSource(t)
	for _, needle := range []string{
		"trigger.setAttribute('role', 'combobox')",
		"trigger.setAttribute('aria-expanded', 'true')",
		"menu.setAttribute('role', 'listbox')",
		"item.setAttribute('role', 'option')",
		"function typeahead(ch)",
		"@media (prefers-reduced-motion: reduce)",
		"App._calModalMode && document.querySelector('[data-cal-overlay]')",
		"function restoreFocus(target)",
	} {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard missing accessibility mechanism %q", needle)
		}
	}
}

// Editing a setting must show the save bar at once. The bar was drawn only with the page, so
// an edit showed nothing until an unrelated re-render; Settings also kept its own copy of the
// bar beside the shared one.
func TestDashboard_SaveBarFollowsEdits(t *testing.T) {
	content := dashboardSource(t)
	for _, needle := range []string{
		"Object.defineProperty(App, '_settingsDirty'",
		"_syncSettingsSaveBar: function()",
		"var actions = self._renderSettingsSaveBar();",
	} {
		if !strings.Contains(content, needle) {
			t.Errorf("dashboard missing %q", needle)
		}
	}
	if n := strings.Count(content, `'<div class="settings-savebar" `); n != 1 {
		t.Errorf("save bar markup appears %d times; want one shared renderer", n)
	}
}

// Overview charts show only recorded history. The cards repeated one current value across
// 24 buckets and reported 24h lows, highs and peaks from that invented line.
func TestDashboard_OverviewChartsOnlyRecordedHistory(t *testing.T) {
	content := dashboardSource(t)
	if strings.Contains(content, "repeatedSeries") {
		t.Error("dashboard still builds a series by repeating one value")
	}
	if !strings.Contains(content, "if (!series || series.length < 2) return '<div class=\"cc-spark-empty\">No history recorded</div>';") {
		t.Error("renderSparkCanvas must draw no chart without a recorded series")
	}
	for _, invented := range []string{"24h Low", "24h High", "% avg over 24h"} {
		if strings.Contains(content, invented) {
			t.Errorf("dashboard still reports %q, which no recorded series backs", invented)
		}
	}
}

// A Session hit in the command palette opens the session. It opened the Metrics traces tab.
func TestDashboard_PaletteSessionOpensSession(t *testing.T) {
	content := dashboardSource(t)
	i := strings.Index(content, "type: 'Session'")
	if i < 0 {
		t.Fatal("palette has no Session entries")
	}
	end := strings.Index(content[i:], "} }); });")
	entry := content[i : i+end]
	if strings.Contains(entry, "'metrics'") || !strings.Contains(entry, "cmdkGo('sessions')") {
		t.Errorf("palette Session entry must open the Sessions page; got %q", entry)
	}
}

// Settings shows one view control and one info banner. The page had Form/Access Control
// tabs beside a Form/TOML pill (two "Form" buttons) and a helper banner that repeated
// the info strip.
func TestDashboard_SettingsHasOneViewControl(t *testing.T) {
	content := dashboardSource(t)
	if n := strings.Count(content, `data-settings-mode="form"`); n != 1 {
		t.Errorf("found %d Form view controls on Settings; want 1", n)
	}
	if strings.Contains(content, "'settings-helper'") {
		t.Error("Settings still has the generic helper banner beside its info strip")
	}
}

// Every configured channel with an enabled flag gets the header badge and toggle. Slack
// and Calendar have no CHANNEL_META entry and showed only a title.
func TestDashboard_UnlistedChannelsGetEnabledHeader(t *testing.T) {
	content := dashboardSource(t)
	i := strings.Index(content, "Render any remaining non-channel keys in the channels section")
	if i < 0 {
		t.Fatal("channel fallback renderer not found")
	}
	fallback := content[i : i+2500]
	if !strings.Contains(fallback, `data-settings-path="' + esc(path) + '.enabled"`) {
		t.Error("channel fallback renderer has no enabled toggle")
	}
}

// One agent label per session in the table and the header. The table printed the raw
// agent id while the header printed the display name.
func TestDashboard_SessionAgentLabelShared(t *testing.T) {
	content := dashboardSource(t)
	if !strings.Contains(content, `esc(sessionAgentLabel(s.agent_id, ''))`) {
		t.Error("Sessions table agent cell must use sessionAgentLabel")
	}
	if strings.Contains(content, "agent_name: AGENT_DISPLAY_NAME") {
		t.Error("session openers must not copy the root display name onto every session")
	}
}

// Palette jumps change the URL hash, so a reload stays on the page the palette opened.
func TestDashboard_PaletteJumpsUseHash(t *testing.T) {
	content := dashboardSource(t)
	i := strings.Index(content, "function cmdkBuild(q)")
	j := strings.Index(content, "function cmdkRender()")
	if i < 0 || j < i {
		t.Fatal("palette builder not found")
	}
	if strings.Contains(content[i:j], "App.navigate(") {
		t.Error("palette entries call App.navigate directly and leave the old page in the URL")
	}
}
