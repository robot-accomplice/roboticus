package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/session"
)

// steeringSkillMatcher is a test double that returns whatever dispatch it is
// configured with, regardless of input.
type steeringSkillMatcher struct {
	dispatch *SkillDispatch
}

func (s *steeringSkillMatcher) TryMatch(_ context.Context, _ *session.Session, _ string) *SkillDispatch {
	return s.dispatch
}

func newSkillStageContext() *pipelineContext {
	pc := &pipelineContext{
		cfg:     PresetAPI(),
		input:   Input{AgentID: "a1"},
		session: NewSession("s1", "a1", "TestBot"),
		tr:      trace.NewTraceRecorder(),
		dr:      turndiag.NewTurnDiagnosticsRecorder("s1", "t1", "api"),
		turnID:  "t1",
		content: "explain the ghola skill",
	}
	pc.cfg.SkillFirstEnabled = true
	pc.secClaim = core.SecurityClaim{Authority: core.AuthorityOperator}
	return pc
}

// TestStageSkillFirst_InstructionSteersDoesNotReplace asserts an instruction
// skill match injects steering onto the session and falls through to inference
// (no short-circuit Outcome). Design north-star: never replace the model's
// answer with canned text.
func TestStageSkillFirst_InstructionSteersDoesNotReplace(t *testing.T) {
	const guidance = "Use ghola to make HTTP requests from the command line."
	pipe := New(PipelineDeps{
		Skills: &steeringSkillMatcher{dispatch: &SkillDispatch{Guidance: guidance}},
	})
	pc := newSkillStageContext()

	out, err := pipe.stageSkillFirst(context.Background(), pc)
	if err != nil {
		t.Fatalf("stageSkillFirst: %v", err)
	}
	if out != nil {
		t.Fatalf("instruction skill must fall through to inference, got short-circuit content %q", out.Content)
	}
	if got := pc.session.SkillGuidance(); got != guidance {
		t.Errorf("session skill guidance = %q, want %q", got, guidance)
	}
}

// TestStageSkillFirst_StructuredShortCircuits asserts a structured (tool-chain)
// dispatch still short-circuits the turn with its real Outcome.
func TestStageSkillFirst_StructuredShortCircuits(t *testing.T) {
	pipe := New(PipelineDeps{
		Skills: &steeringSkillMatcher{dispatch: &SkillDispatch{
			Outcome: &Outcome{SessionID: "s1", Content: "tool chain result"},
		}},
	})
	pc := newSkillStageContext()

	out, err := pipe.stageSkillFirst(context.Background(), pc)
	if err != nil {
		t.Fatalf("stageSkillFirst: %v", err)
	}
	if out == nil {
		t.Fatal("structured skill must short-circuit with an Outcome")
	}
	if out.Content != "tool chain result" {
		t.Errorf("content = %q, want %q", out.Content, "tool chain result")
	}
	if pc.session.SkillGuidance() != "" {
		t.Errorf("structured skill must not set steering guidance, got %q", pc.session.SkillGuidance())
	}
}
