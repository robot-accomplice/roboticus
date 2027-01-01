package pipeline

import (
	"context"
	"roboticus/internal/pipeline/trace"
	"strings"
	"testing"
)

// Turn 3c7099a5 (loyd, 2026-11-18): the operator answered "yes" to a pending
// send_email. Short-followup expansion rewrote "yes" into harness text
// ("Resolved pending action", "Original user task", ...). The decomposition
// stage derived the verifier's subgoals from that harness text, so the
// verifier demanded work the operator never asked for, and the tool-less retry fabricated "Sent the email."
// The verifier must judge the reply against what the operator said, not
// against text the harness wrote.
func TestStageDecomposition_ExpandedFollowupKeepsHarnessTextOutOfSubgoals(t *testing.T) {
	pipe := New(PipelineDeps{})
	sess := NewSession("sess-yes", "agent-1", "Duncan")
	// Recorded bytes of turn 3c7099a5's history (loyd session, messages 9-10).
	sess.AddUserMessage("approved!  send it with me in CC")
	sess.AddAssistantMessage(recordedDraftReply, nil)
	sess.AddUserMessage("yes")

	expanded, _ := contextualizeShortFollowup(sess, "yes", func(string, string) bool { return false })
	if strings.TrimSpace(expanded) == "yes" {
		t.Fatal("precondition: short-followup expansion did not rewrite \"yes\"; the test no longer reproduces turn 3c7099a5")
	}

	pc := &pipelineContext{session: sess, content: expanded, storedContent: "yes", tr: trace.NewTraceRecorder()}
	pc.cfg.DecompositionGate = true
	pipe.stageDecomposition(context.Background(), pc)

	// The verifier pass is deleted. Subgoals are still derived from the same
	// decomposition state, now only to be WRITTEN to executive memory, so the
	// harness-text contamination this turn exposed is still a live defect there.
	ectx := pipe.buildExecutiveContext(sess)
	for _, goal := range ectx.Subgoals {
		for _, harness := range []string{"Resolved pending action", "Original user task"} {
			if strings.Contains(goal, harness) {
				t.Fatalf("executive subgoal %q carries harness text %q, not the operator's words", goal, harness)
			}
		}
	}
}
