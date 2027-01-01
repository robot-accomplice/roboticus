package pipeline

import (
	"testing"

	"roboticus/internal/llm"
	"roboticus/internal/pipeline/guards"
)

// A guard that replaces the user-visible answer must record what it saw.
//
// On the 2026-08-03 baseline-primary soak the weak-model floor rewrote a turn's answer to "the
// web tool didn't run this turn" while turn_diagnostic_events recorded http_fetch with
// status=success on that same turn. The guard rewrites only when SuccessfulToolResults == 0, so
// its view disagreed with the diagnostics -- and WHICH cause applied could not be determined,
// because nothing recorded the guard's inputs. The turn carried no guard_content_rewrite event
// at all (that helper fires only on the direct path), and guard_contract_evaluated named the
// contract without saying what it had been shown.
//
// These tests pin the property that makes the next occurrence diagnosable: the recorded facts
// must SEPARATE "no tool ran" from "a tool ran and the guard could not see it". A field set that
// cannot tell those apart leaves the same hole.

func toolMsgSession(t *testing.T, toolNames ...string) *Session {
	t.Helper()
	s := NewSession("s-guard", "a", "n")
	msgs := []llm.Message{{Role: "user", Content: "use a web tool and tell me the title"}}
	for _, n := range toolNames {
		msgs = append(msgs, llm.Message{Role: "tool", Name: n, Content: "Source URL: https://example.com\nHTTP 200 OK"})
	}
	s.SetMessages(msgs)
	return s
}

// TestGuardDecisionInputs_DistinguishesNoToolFromUnseenTool is the assertion that matters. The
// two states produce identical guard behaviour and must produce DIFFERENT recorded state.
func TestGuardDecisionInputs_DistinguishesNoToolFromUnseenTool(t *testing.T) {
	// State A: genuinely nothing ran.
	noTool := guardDecisionInputs(toolMsgSession(t), &guards.GuardContext{
		RequiredActionEvidence: []string{"web_read"},
	})
	// State B: a tool RAN (it is in the session) but the guard's context did not carry it --
	// the shape that produced the false "didn't run" claim.
	unseen := guardDecisionInputs(toolMsgSession(t, "http_fetch"), &guards.GuardContext{
		RequiredActionEvidence: []string{"web_read"},
	})

	if noTool["tool_messages_in_session"] == unseen["tool_messages_in_session"] {
		t.Fatalf("both states record tool_messages_in_session=%v, so recorded state still cannot "+
			"tell 'no tool ran' from 'a tool ran and the guard could not see it'. That is the exact "+
			"ambiguity this exists to remove.", noTool["tool_messages_in_session"])
	}
	if unseen["tool_messages_in_session"].(int) != 1 {
		t.Errorf("tool_messages_in_session = %v, want 1", unseen["tool_messages_in_session"])
	}
	if unseen["successful_tool_results"].(int) != 0 {
		t.Errorf("successful_tool_results = %v, want 0: the guard saw nothing, which is the point",
			unseen["successful_tool_results"])
	}
	// Together those two fields ARE the diagnosis: a tool message exists, the guard counted none.
}

// TestGuardDecisionInputs_RecordsWhatTheGuardActuallySaw covers the ordinary case, so the fields
// are trustworthy when they agree rather than only when they disagree.
func TestGuardDecisionInputs_RecordsWhatTheGuardActuallySaw(t *testing.T) {
	gc := &guards.GuardContext{
		RequiredActionEvidence: []string{"web_read"},
		ToolResults: []guards.ToolResultEntry{
			{ToolName: "http_fetch", Output: "Source URL: https://example.com\nHTTP 200 OK"},
		},
	}
	got := guardDecisionInputs(toolMsgSession(t, "http_fetch"), gc)

	if got["tool_results_seen"].(int) != 1 {
		t.Errorf("tool_results_seen = %v, want 1", got["tool_results_seen"])
	}
	names, _ := got["tool_names_seen"].([]string)
	if len(names) != 1 || names[0] != "http_fetch" {
		t.Errorf("tool_names_seen = %v, want [http_fetch]: naming the tool is what lets a reader "+
			"check the guard's claim against the tool that actually ran", names)
	}
	if got["successful_tool_results"].(int) != 1 {
		t.Errorf("successful_tool_results = %v, want 1", got["successful_tool_results"])
	}
}

// TestGuardDecisionInputs_NilSafe. Diagnostics must never be the thing that breaks a turn.
func TestGuardDecisionInputs_NilSafe(t *testing.T) {
	if got := guardDecisionInputs(nil, nil); len(got) != 0 {
		t.Errorf("want an empty map for nil inputs, got %v", got)
	}
}

// TestWithGuardDecisionInputs_DoesNotOverwriteExistingFields. The merge is additive; an event's
// own reporting wins.
func TestWithGuardDecisionInputs_DoesNotOverwriteExistingFields(t *testing.T) {
	details := map[string]any{"violations": []string{"execution_truth"}, "tool_results_seen": 99}
	out := withGuardDecisionInputs(details, toolMsgSession(t, "http_fetch"), &guards.GuardContext{})
	if out["tool_results_seen"].(int) != 99 {
		t.Errorf("tool_results_seen = %v: a diagnostic addition must not clobber a field the event "+
			"already reports", out["tool_results_seen"])
	}
	if out["tool_messages_in_session"].(int) != 1 {
		t.Errorf("the non-colliding field should still be added, got %v", out["tool_messages_in_session"])
	}
}
