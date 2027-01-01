package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// TestRecentConversation_IncludesHistoryNotJustLastUser is the foundation for
// promoting LittleLamb from backstop to the deterministic tool-caller: the router
// judges tool-necessity from the drafted reply (v1.3.10) but was blind to the
// CONVERSATION. A context-answerable turn ("repeat the values I gave you") needs
// the earlier turn where the values were provided, or the router can't tell a
// legitimate DIRECT_ANSWER from a give-up. recentConversation renders the recent
// turns (not just the last user message, and not system-prompt noise) so the
// router decides against what was actually said.
func TestRecentConversation_IncludesHistoryNotJustLastUser(t *testing.T) {
	req := &llm.Request{Messages: []llm.Message{
		{Role: "system", Content: "you are an agent with tools"},
		{Role: "user", Content: "The values are 9300, us-west-2, and $500."},
		{Role: "assistant", Content: "Noted."},
		{Role: "user", Content: "Repeat them back."},
	}}

	got := recentConversation(req)

	if !strings.Contains(got, "9300") {
		t.Fatalf("must include earlier context (values given two turns ago) so a context-answerable turn routes to DIRECT_ANSWER; got:\n%s", got)
	}
	if !strings.Contains(got, "Repeat them back") {
		t.Fatalf("must include the latest request; got:\n%s", got)
	}
	if strings.Contains(got, "you are an agent with tools") {
		t.Fatalf("must skip system-prompt noise (keeps the minimal-prompt router lean); got:\n%s", got)
	}
	if got := recentConversation(nil); got != "" {
		t.Fatalf("nil request must yield empty string, got %q", got)
	}
}
