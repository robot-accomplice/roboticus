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

	// Redirect-only pages: present in the nav `pages` allowlist so saved
	// #efficiency / #recommendations hashes still resolve, but intentionally
	// routed to another renderer by App.navigate (both redirect to 'metrics'
	// after Prompt Performance was retired, C3). They legitimately have no
	// renderXxx of their own, so exempt them from the renderer requirement.
	redirectOnly := map[string]bool{"efficiency": true, "recommendations": true}

	// For each page, verify a renderXxx function exists.
	for _, page := range pages {
		if redirectOnly[page] {
			continue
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
