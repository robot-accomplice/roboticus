package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/session"
)

func webTurnSession(t *testing.T) *session.Session {
	t.Helper()
	s := session.New("s-incremental", "a", "Bot")
	s.AddUserMessage("find roles and record each one you shortlist")
	s.SetRequiredActionEvidence([]string{string(tools.OperationWebRead)})
	return s
}

func defsFor(names ...string) []llm.ToolDef {
	out := make([]llm.ToolDef, 0, len(names))
	for _, n := range names {
		out = append(out, llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: n}})
	}
	return out
}

// TestProofObligations_RequireRecordingEachItemAsItCompletes is the durable-progress rule.
//
// MEASURED FAILURE (gate turns 87bb738f and 7f3645fc, 2026-08-10): 85 and 97 react turns of real
// work, and ZERO task-level durable writes between them. The second hit the turn ceiling
// (turn_ceiling_partial_answer) and every one of those 97 turns was discarded, because the whole
// value of the workflow was held in volatile context and released only in a final message that
// never came.
//
// Every existing obligation is about the FINAL message: finalize from observed evidence, do not
// answer from memory, call a web-read tool first. None asks a long workflow to bank a completed
// item before starting the next. That makes a multi-step turn all-or-nothing, and the "all" arrives
// at the least reliable moment there is.
func TestProofObligations_RequireRecordingEachItemAsItCompletes(t *testing.T) {
	got := buildTurnProofObligations(webTurnSession(t), defsFor("browser_read_page", "write_file"))
	low := strings.ToLower(got)

	if !strings.Contains(low, "write_file") {
		t.Errorf("the obligation must NAME the selected persistence tool, as the web-read obligations "+
			"name their tools; got:\n%s", got)
	}
	for _, want := range []string{"record", "before"} {
		if !strings.Contains(low, want) {
			t.Errorf("the obligation must require recording each completed item BEFORE continuing; "+
				"missing %q in:\n%s", want, got)
		}
	}
}

// It must NOT fire when nothing on the surface can persist. Obliging an agent to do what its tools
// cannot do is the same defect as advertising skills a surface cannot dispatch, which was fixed
// hours earlier the same day.
func TestProofObligations_NoRecordingDemandWithoutAPersistenceTool(t *testing.T) {
	got := buildTurnProofObligations(webTurnSession(t), defsFor("browser_read_page", "browser_click"))
	if strings.Contains(strings.ToLower(got), "record each") {
		t.Errorf("demanded incremental recording with no persistence tool selected; got:\n%s", got)
	}
}

// And not on a turn that is not a multi-step external workflow: a one-shot question with a write
// tool on the surface must not be told to keep a running record.
func TestProofObligations_NoRecordingDemandOnANonWebTurn(t *testing.T) {
	s := session.New("s-plain", "a", "Bot")
	s.AddUserMessage("what is 2+2?")
	if got := buildTurnProofObligations(s, defsFor("write_file")); strings.Contains(strings.ToLower(got), "record each") {
		t.Errorf("incremental-recording obligation leaked onto a non-workflow turn; got:\n%s", got)
	}
}
