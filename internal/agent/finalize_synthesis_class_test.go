package agent

import (
	"strings"
	"testing"
)

// synthesizeFromToolResults OUTRANKS the model's own draft, so anything it admits
// becomes the user's answer. Its filters exclude self-describing tools BY NAME, and the
// enumeration had a hole: get_tool_list, the sibling of the classified request_tools and
// doing the identical job of describing the agent's own tool surface, was classified
// nowhere and therefore invisible to every filter.
//
// REPRODUCED LIVE (2026-08-27, isolated instance rca-history-repro): "What is 2+2? One
// word." was answered "No memory entry with id 'task_status_...'. Recall by topic instead:
// call recall_memory with a query describing what you need. No tools match \"sum\". Try a
// broader query" -- the joined output of recall_memory and get_tool_list, neither of which
// observed anything about the world. The framework recorded selection_diverged=true: it
// knew it had replaced the model's answer with its own machinery, and shipped it anyway.
//
// That answer is then summarised into the session's topic history as the OUTCOME of the
// turn, so every later turn is told the answer to "what is 2+2" was memory-subsystem
// noise. That is why the baseline-primary soak stage failed 30 scenarios with its
// continuity slices at exactly 0.0.
func TestSynthesisRefusesToolsThatObservedNothing(t *testing.T) {
	l := &Loop{}
	sess := NewSession("s1", "a1", "Bot")
	sess.AddUserMessage("What is 2+2? One word.")
	sess.AddToolResult("c1", "recall_memory",
		"No memory entry with id 'task_status_e0c8b49876cadd16ac1eb7bb44b16f64'. Recall by topic instead: call recall_memory with a query describing what you need.", false)
	sess.AddToolResult("c2", "get_tool_list",
		"No tools match \"sum\". Try a broader query or call get_tool_list without a query for the full catalog.", false)

	got := l.synthesizeFromToolResults(sess)
	if strings.TrimSpace(got) != "" {
		t.Fatalf("synthesis built an answer out of the agent's own machinery: %q\n"+
			"neither recall_memory (a miss) nor get_tool_list (the tool catalog) observed anything "+
			"about the world, and this output OUTRANKS the model's own draft", got)
	}
}

// The class fix: a tool nobody classified must never contribute. Enumerating the
// self-describing tools means the next unclassified tool ships its output as an answer,
// which is exactly how get_tool_list got through.
func TestSynthesisRefusesAnUnclassifiedTool(t *testing.T) {
	l := &Loop{}
	sess := NewSession("s2", "a1", "Bot")
	sess.AddUserMessage("What is 2+2?")
	sess.AddToolResult("c1", "some_future_introspection_tool",
		"The agent currently has 43 capabilities loaded and 2 pending.", false)

	if got := l.synthesizeFromToolResults(sess); strings.TrimSpace(got) != "" {
		t.Fatalf("an unclassified tool contributed to a user-facing answer: %q", got)
	}
}

// And a genuine external observation must STILL synthesize, or the fix would have bought
// safety by disabling the feature.
func TestSynthesisStillUsesRealObservations(t *testing.T) {
	l := &Loop{}
	sess := NewSession("s3", "a1", "Bot")
	sess.AddUserMessage("What is in the config file?")
	sess.AddToolResult("c1", "read_file", "port = 18789\nbind = \"localhost\"", false)

	got := l.synthesizeFromToolResults(sess)
	if !strings.Contains(got, "18789") {
		t.Fatalf("a real file read no longer contributes to synthesis: %q", got)
	}
}
