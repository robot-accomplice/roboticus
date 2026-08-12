// Code organization: test file split by responsibility (~500-line cap).

package daemon

import (
	"context"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/core"
)

// The judge is a boot PRECONDITION, not an optional dependency. An absent one does not switch the
// answer check off -- the loop fails closed, so every unevidenced draft is rejected, retried to the
// idle threshold and then shipped with a warning. That is a running daemon quietly producing bad
// turns, which is far harder to notice than a refused boot.
func TestNewDraftAnswerJudge_AbsentWithoutAnLLMService(t *testing.T) {
	if j := newDraftAnswerJudge(nil, &core.Config{}); j != nil {
		t.Fatal("a judge was built with no LLM service behind it; boot must refuse instead")
	}
	if j := newDraftAnswerJudge(nil, nil); j != nil {
		t.Fatal("a judge was built with no configuration; boot must refuse instead")
	}
}

// An adjudication that never happened must not be reported as a verdict. The second return is what
// separates "the judge decided this is not an answer" from "the judge could not be reached", and
// collapsing the two would let a judge timing out at its budget read as a confident rejection.
func TestDraftAnswerJudgeAdapter_NoJudgeYieldsNoVerdict(t *testing.T) {
	a := &draftAnswerJudgeAdapter{judge: nil}
	answers, known, rejection := a.DraftAnswersRequest(context.Background(), "list my notes", "here they are", nil, "")
	if known {
		t.Fatal("an unreachable judge reported a usable verdict")
	}
	if answers {
		t.Fatal("an unreachable judge reported the draft as an answer")
	}
	// An unreachable judge states no class either. Unknown is the fail-closed direction, so a turn
	// whose judge was down cannot ship the draft it never adjudicated.
	if rejection != agent.DraftRejectionUnknown {
		t.Fatalf("rejection = %q, want unknown for an unreachable judge", rejection)
	}
}
