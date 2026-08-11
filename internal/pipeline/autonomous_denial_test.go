package pipeline

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// The failure this replaces, from the 2026-08-11 cloud battery: the "quiet ticker" cron was asked
// to record a tick with no tool on its surface that could record anything, answered "Tick
// recorded." four times, was correctly refused each time by the answer judge, churned, and returned
// nothing — which surfaced to the scheduler as
// "guard retries exhausted: standard inference rejected empty assistant content".
//
// The replacement has exactly one job and one hazard. The job: say what actually happened, once.
// The hazard: a substituted answer must never read as success, or a failed scheduled task starts
// reporting as a completed one and the gate that caught this stops catching it.
func TestHonestAutonomousDenial_NoToolRanAtAll(t *testing.T) {
	sess := newDenialSession(nil)
	denial := honestAutonomousDenial(sess)

	if !strings.Contains(denial, "did not complete") {
		t.Errorf("denial does not state the task failed: %q", denial)
	}
	// The distinction that points at the real defect: nothing was ATTEMPTED, which implicates the
	// tool surface, not the execution.
	if !strings.Contains(denial, "No tool was run") {
		t.Errorf("denial does not distinguish 'never attempted' from 'attempted and failed': %q", denial)
	}
	if !strings.Contains(denial, "failed run, not a completed one") {
		t.Errorf("denial does not tell the reader to treat this as a failure: %q", denial)
	}
}

// A denial must not silently launder a partial run into "nothing happened": side effects that DID
// commit have to stay visible, or the next run repeats them.
func TestHonestAutonomousDenial_ReportsTheStepsThatRan(t *testing.T) {
	sess := newDenialSession(nil)
	sess.AddAssistantMessage("", []llm.ToolCall{{ID: "c1", Function: llm.ToolCallFunc{Name: "http_fetch"}}})
	sess.AddToolResult("c1", "http_fetch", "200 OK", false)
	sess.AddAssistantMessage("", []llm.ToolCall{{ID: "c2", Function: llm.ToolCallFunc{Name: "write_memory"}}})
	sess.AddToolResult("c2", "write_memory", "error: denied", true)

	denial := honestAutonomousDenial(sess)
	if !strings.Contains(denial, "http_fetch — ran") {
		t.Errorf("a tool call that succeeded is missing from the trail: %q", denial)
	}
	if !strings.Contains(denial, "write_memory — failed") {
		t.Errorf("a tool call that failed is missing or mislabelled: %q", denial)
	}
	if !strings.Contains(denial, "2 tool call(s), 1 failed") {
		t.Errorf("denial does not count what ran against what failed: %q", denial)
	}
}

// The one thing a substituted answer must never do.
func TestHonestAutonomousDenial_NeverReadsAsSuccess(t *testing.T) {
	for name, sess := range map[string]*Session{
		"no tools":        newDenialSession(nil),
		"one failed tool": failedToolSession(),
	} {
		denial := strings.ToLower(honestAutonomousDenial(sess))
		for _, claim := range []string{"recorded.", "completed successfully", "done.", "task complete"} {
			if strings.Contains(denial, claim) {
				t.Errorf("%s: denial contains a success claim %q: %q", name, claim, denial)
			}
		}
		if !strings.Contains(denial, "did not complete") {
			t.Errorf("%s: denial omits the failure statement: %q", name, denial)
		}
	}
}

func newDenialSession(_ []llm.Message) *Session {
	sess := NewSession("cron-sess", "agent", "Test")
	sess.SetAutonomous(true)
	return sess
}

func failedToolSession() *Session {
	sess := newDenialSession(nil)
	sess.AddAssistantMessage("", []llm.ToolCall{{ID: "c1", Function: llm.ToolCallFunc{Name: "write_memory"}}})
	sess.AddToolResult("c1", "write_memory", "error", true)
	return sess
}
