package api

import (
	"strings"
	"testing"
)

// Settings shows each section's essential fields and puts every other field in a closed
// per-section "Advanced settings" expander. The split follows the schema's essential and
// critical flags (configstate.essentialFields, criticalFields), so the server owns the list.
// The raw config key is in the label tooltip, not printed under every label.
func TestDashboard_SettingsAdvancedExpanderFollowsSchema(t *testing.T) {
	content := dashboardSource(t)
	for _, want := range []string{
		// The split reads the schema flags.
		"return !!(sf && (sf.essential || sf.critical));",
		// Every field row goes through the split, not straight to the page.
		"if (_advSink !== null && !_isEssentialPath(path)) _advSink += row;",
		// Advanced rows end up in a closed expander inside their own section.
		`'<details class="settings-advanced" data-settings-advanced="' + esc(section) + '"><summary>Advanced settings</summary>'`,
		// Nested groups (Filesystem) split with their heading.
		"_emitNested('Filesystem', function() {",
		// The raw key is a tooltip, from the one label helper every config page uses.
		`function settingsLabelCell(label, configPath, tooltipHtml, badges) {
    return '<div class="settings-label" title="' + esc('Config key: ' + configPath) + '">'`,
	} {
		if !strings.Contains(content, want) {
			t.Errorf("settings advanced split: %s missing", want)
		}
	}
	// A field row that bypasses _emitRow would always show, whatever the schema says.
	for _, bypass := range []string{
		`html += '<div class="settings-row">' + labelCell`,
	} {
		if strings.Contains(content, bypass) {
			t.Errorf("a settings field row bypasses the advanced split: %s", bypass)
		}
	}
	if strings.Contains(content, `font-size:0.6rem;color:var(--outline);text-transform:none;letter-spacing:0;margin-top:0.2rem">`) {
		t.Error("a config page prints the raw config key under every label again")
	}
	if n := strings.Count(content, "var fieldLabelCell = function(displayKey, configPath, tooltipHtml, badges) {\n        return settingsLabelCell("); n != 2 {
		t.Errorf("wallet and channel editors delegate to settingsLabelCell %d times, want 2", n)
	}
}

// Models puts tuning behind Advanced too: provider cards show the schema's
// essential_provider_keys and put the other keys in a closed expander, and the routing
// weights sit in a closed drawer. Local runtime text names what the operator gets, not the
// engine; the engine names stay in tooltips.
func TestDashboard_ModelsAdvancedAndPlainLabels(t *testing.T) {
	content := dashboardSource(t)
	for _, want := range []string{
		"var essentialProviderKeys = ((self._configSnapshot && self._configSnapshot.schema) || {}).essential_provider_keys || [];",
		"if (essentialProviderKeys.indexOf(pKey) >= 0) html += row;",
		`'<details class="settings-advanced" data-provider-advanced="' + esc(pName) + '"><summary>Advanced settings</summary>'`,
		`<details class="settings-advanced card" style="margin-top:1.25rem;padding-bottom:0.75rem"><summary title="Metascore weights (6-axis routing profile)">Custom routing weights (Advanced)</summary>`,
		"heroTitle = host.enabled ? 'On-device chat is not running' : 'On-device chat is off';",
		`>Memory search quality</div>`,
	} {
		if !strings.Contains(content, want) {
			t.Errorf("models disclosure: %s missing", want)
		}
	}
	for _, jargon := range []string{
		"'Runs on the bundled sidecar'",
		"'Bundled chat host is off'",
		">Behavioral Correction — Embedding<",
		">Provision &amp; activate local model<",
	} {
		if strings.Contains(content, jargon) {
			t.Errorf("models page shows engine jargon as primary text again: %s", jargon)
		}
	}
}

// An edit on a page repaints that page. A foreground repaint drops scroll and closes every
// <details>, so it would close the Advanced expander the operator is editing in. Editors
// repaint through App.rerender, a background repaint that keeps view state.
func TestDashboard_EditorRepaintKeepsAdvancedOpen(t *testing.T) {
	content := dashboardSource(t)
	if !strings.Contains(content, "rerender: function() {\n      return this.navigate(this.page, { background: true });") {
		t.Fatal("App.rerender is missing or no longer a background repaint")
	}
	for _, foreground := range []string{
		"App.navigate(App.page); // re-render the page this editor is on",
		"App.navigate(App.page || 'models');",
	} {
		if strings.Contains(content, foreground) {
			t.Errorf("an editor repaints in the foreground and closes open expanders: %s", foreground)
		}
	}
}

// Memory, Agents and the Settings tab row follow the same disclosure: plain names first,
// technical names in tooltips, diagnostics and expert views marked Advanced.
func TestDashboard_MemoryAgentsSettingsDisclosure(t *testing.T) {
	content := dashboardSource(t)
	for _, want := range []string{
		`data-tab="working" title="Working memory: context for the current session">Short-term</button>`,
		`data-tab="episodic" title="Episodic memory: what happened in past sessions">History</button>`,
		`data-tab="semantic" title="Semantic memory: facts and knowledge, by category">Facts</button>`,
		`<summary title="Retrieval health: hit rate, similarity, budget use, tier breakdown">Recall diagnostics</summary>`,
		`title="Agency authority">Proactive behavior and safety</div>`,
		`<details class="settings-advanced"><summary>How changes are applied</summary>`,
		`<span class="tabs-group-label" aria-hidden="true">Advanced</span>`,
	} {
		if !strings.Contains(content, want) {
			t.Errorf("disclosure: %s missing", want)
		}
	}
}
