package api

import (
	"strings"
	"testing"
)

// The Overview first-run checklist marks a step done only from live server state, so it stays
// true when the operator sets Roboticus up from the CLI or a config file. Each step must read the
// exact field the server emits; those fields are pinned on the server side by
// statusview.TestReadAgentStatus_ReportsChatRouteConfigured (chat_route_configured), BuildSessionsPayload
// (turn_count) and the channelstate tests (status "configured").
func TestDashboard_SetupChecklistReadsServerState(t *testing.T) {
	content := dashboardSource(t)
	for _, read := range []string{
		"done: agentStatus.chat_route_configured === true",
		"return (s.turn_count || 0) > 0;",
		"return c.status === 'configured';",
	} {
		if !strings.Contains(content, read) {
			t.Errorf("checklist step does not read server state: %s missing", read)
		}
	}
	// An unknown state is not "not done": the checklist waits for both snapshots.
	if !strings.Contains(content, "if (!agentStatus || !sessionsSnap) return null;") {
		t.Error("checklist renders before agent status and sessions have arrived")
	}
	// Each open step carries an in-app action, not prose that names a page.
	for _, nav := range []string{"nav: 'models'", "nav: 'sessions'", "nav: 'integrations'"} {
		if !strings.Contains(content, nav) {
			t.Errorf("checklist step has no in-app action: %s missing", nav)
		}
	}
	if strings.Contains(content, "<strong>Quick Start</strong>") {
		t.Error("the static Quick Start text is back; it ignores what the operator has done")
	}
}
