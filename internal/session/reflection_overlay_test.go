package session

import (
	"strings"
	"testing"
)

// TestTOTOF_RenderOverlay_OmitsHistoryDuplicates (RCA #1 / Render-2): the compact
// trailing overlay carries ONLY the open issues and the finalization instruction. The
// task, authoritative observed results, and key tool outcomes are omitted because the
// request already carries the full conversation history above the overlay — restating
// them was the msg7≈msg2 re-prefill. The full Render() still emits everything (legacy).
func TestTOTOF_RenderOverlay_OmitsHistoryDuplicates(t *testing.T) {
	totof := TOTOF{
		UserTask:                    "deploy the service and report status",
		AuthoritativeObservedResult: []string{"deploy exited 0", "health check green"},
		ToolOutcomes:                []TOTOFToolOutcome{{ToolName: "bash", Status: "ok", Outcome: "deployed"}},
		OpenIssues:                  []string{"rollback plan not confirmed"},
		FinalizationInstruction:     "Write the final answer now.",
	}

	overlay := totof.RenderOverlay()
	for _, want := range []string{totofHeaderOpenIssues, totofHeaderFinalization, "rollback plan not confirmed"} {
		if !strings.Contains(overlay, want) {
			t.Fatalf("overlay missing %q\n---\n%s", want, overlay)
		}
	}
	for _, banned := range []string{totofHeaderTask, totofHeaderObserved, totofHeaderToolOutcomes} {
		if strings.Contains(overlay, banned) {
			t.Fatalf("compact overlay must omit %q (history duplicate)\n---\n%s", banned, overlay)
		}
	}

	// The full render still carries every section for the legacy Messages() path.
	full := totof.Render()
	for _, want := range []string{totofHeaderTask, totofHeaderObserved, totofHeaderToolOutcomes, totofHeaderFinalization} {
		if !strings.Contains(full, want) {
			t.Fatalf("full Render() must still contain %q\n---\n%s", want, full)
		}
	}
}

// TestContinuationArtifact_RenderOverlay_OmitsHistoryDuplicates: same contract for the
// continuation overlay — open issues, remaining work, and the continuation instruction,
// but not the restated task/observations/tool outcomes.
func TestContinuationArtifact_RenderOverlay_OmitsHistoryDuplicates(t *testing.T) {
	c := ContinuationArtifact{
		Task:                      "gather the sources",
		AuthoritativeObservations: []string{"found 3 sources"},
		ToolOutcomes:              []TOTOFToolOutcome{{ToolName: "search", Status: "ok", Outcome: "3 hits"}},
		OpenIssues:                []string{"source 2 paywalled"},
		RemainingWork:             "read the remaining source",
		ContinuationInstruction:   "Continue execution.",
	}
	overlay := c.RenderOverlay()
	for _, want := range []string{"OPEN ISSUES", "REMAINING WORK", "CONTINUATION INSTRUCTION", "source 2 paywalled"} {
		if !strings.Contains(overlay, want) {
			t.Fatalf("continuation overlay missing %q\n---\n%s", want, overlay)
		}
	}
	for _, banned := range []string{"TASK\n", "AUTHORITATIVE OBSERVED RESULTS", "KEY TOOL OUTCOMES"} {
		if strings.Contains(overlay, banned) {
			t.Fatalf("compact continuation overlay must omit %q (history duplicate)\n---\n%s", banned, overlay)
		}
	}
}

func TestCurrentOpenIssues_TaskIssuesOnly(t *testing.T) {
	s := New("open-issues-test", "agent-1", "system")
	s.SetMemoryContext("[Active Memory]\n\n[Contradictions]\n- episodic tier: high score spread (0.75), evidence may be inconsistent\n")
	s.AddUserMessage("Write hello.go")
	s.AddToolResult("call-1", "write_file", "Error: permission denied", true)

	artifact := s.BuildContinuationArtifact("retry write", "Continue.")
	overlay := artifact.RenderOverlay()

	if !strings.Contains(overlay, "Error: permission denied") {
		t.Fatalf("failed tool call must remain in OPEN ISSUES, got:\n%s", overlay)
	}
	if strings.Contains(overlay, "Contradiction:") || strings.Contains(overlay, "score spread") {
		t.Fatalf("memory contradictions must not be injected into OPEN ISSUES, got:\n%s", overlay)
	}
}
