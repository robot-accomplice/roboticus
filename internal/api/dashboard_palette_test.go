package api

import (
	"strings"
	"testing"
)

// A Model, Agent or Skill hit in the command palette must land on that record, not only on
// its page: each hit names the tab that lists the record and the record's target key, and
// each list marks its records with the same key.
func TestDashboard_PaletteHitsTargetTheirRecord(t *testing.T) {
	content := dashboardSource(t)
	for _, run := range []string{
		"cmdkGo('models/providers', 'model:' + n)",
		"cmdkGo('agents/list', 'agent:' + n)",
		"cmdkGo('skills/installed', 'skill:' + n)",
	} {
		if !strings.Contains(content, run) {
			t.Errorf("palette hit does not target its record: %s missing", run)
		}
	}
	for _, mark := range []string{
		`data-cmdk-target="' + esc('model:'`,
		`data-cmdk-target="' + esc('agent:'`,
		`data-cmdk-target="' + esc('skill:'`,
	} {
		if !strings.Contains(content, mark) {
			t.Errorf("record list has no palette target marker: %s missing", mark)
		}
	}
}

// Snapshot repaints arrive within a second of a palette jump. The mark and the focus must
// survive them, or the user sees the record flash and lose focus.
func TestDashboard_PaletteMarkSurvivesBackgroundRepaint(t *testing.T) {
	content := dashboardSource(t)
	capture := extractDelimitedBlock(t, content, "function captureViewState(content)")
	restore := extractDelimitedBlock(t, content, "function restoreViewState(content, state)")
	if !strings.Contains(capture, ".cmdk-hit") {
		t.Error("captureViewState does not record the palette-marked record")
	}
	if !strings.Contains(restore, "state.hit") {
		t.Error("restoreViewState does not re-mark the palette-marked record")
	}
}

// An Overview warning offers an action the user can take in the dashboard. A CLI command
// is no action for a user without a terminal.
func TestDashboard_AttentionOffersInAppActions(t *testing.T) {
	content := dashboardSource(t)
	if strings.Contains(content, "cmd: 'roboticus ") {
		t.Error("an Overview attention item shows a CLI command as its action")
	}
	if !strings.Contains(content, "item.embedProvision") || strings.Count(content, `data-embed-provision="1"`) < 2 {
		t.Error("the embedder warning and the Models page do not share the in-app provision button")
	}
}
