package pipeline

import (
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turnpolicy"
	"strings"
	"testing"
)

// Fix 1. Replays loyd turns 554ea9c0 and 0d2e2cba (2026-11-18). The embedder
// said the turn needed a tool, so the pipeline set tool_choice=required. The
// model answered in prose, the harness rejected the answer, retried, and the
// turn failed. The classifier verdict must shape the first request with a note.
// It must never force tool_choice=required.
func TestToolGroundedTurn_ShapesFirstRequestWithoutForcing(t *testing.T) {
	pipe := New(PipelineDeps{})
	sess := NewSession("sess-grounded", "agent-1", "Test")
	pc := &pipelineContext{
		session: sess,
		content: "what changed in the repo today?",
		tr:      trace.NewTraceRecorder(),
		policy:  turnpolicy.TurnEnvelopePolicy{Weight: turnpolicy.TurnWeightStandard},
	}
	grounded := classify.TurnClassification{RequiresToolMargin: classify.TurnRequiresToolThreshold + 0.01}

	pipe.populateSessionVerificationHints(pc, perception.PerceptionArtifact{}, grounded, nil)
	if sess.ConsumeForceToolCall() {
		t.Fatal("tool-grounded turn armed tool_choice=required; the verdict must shape, not force")
	}
	pipe.stageToolExecutionNote(pc)
	if !strings.Contains(sess.TurnExecutionNote(), toolGroundingExecutionNote) {
		t.Fatalf("first request lost the grounding note: %q", sess.TurnExecutionNote())
	}
}

// A light turn, or a turn the embedder does not ground, gets no note: the
// note must come from the classifier verdict, never from the prompt's words.
func TestToolGroundedTurn_NoNoteWhenNotGrounded(t *testing.T) {
	for name, tc := range map[string]struct {
		weight turnpolicy.TurnWeight
		margin float64
	}{
		"light turn":   {turnpolicy.TurnWeightLight, classify.TurnRequiresToolThreshold + 0.01},
		"not grounded": {turnpolicy.TurnWeightStandard, classify.TurnRequiresToolThreshold - 0.01},
	} {
		t.Run(name, func(t *testing.T) {
			pipe := New(PipelineDeps{})
			sess := NewSession("sess-ungrounded", "agent-1", "Test")
			pc := &pipelineContext{session: sess, content: "what changed in the repo today?", tr: trace.NewTraceRecorder(), policy: turnpolicy.TurnEnvelopePolicy{Weight: tc.weight}}
			pipe.populateSessionVerificationHints(pc, perception.PerceptionArtifact{}, classify.TurnClassification{RequiresToolMargin: tc.margin}, nil)
			pipe.stageToolExecutionNote(pc)
			if strings.Contains(sess.TurnExecutionNote(), toolGroundingExecutionNote) {
				t.Fatalf("note added without a grounding verdict: %q", sess.TurnExecutionNote())
			}
		})
	}
}
