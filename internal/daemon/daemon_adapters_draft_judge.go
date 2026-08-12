// Code organization: part of package daemon, split from daemon_adapters_execution.go by
// responsibility (~500-line cap).

package daemon

import (
	"context"
	"errors"
	"strings"

	"roboticus/internal/agent"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
)

// draftAnswerJudgeAdapter satisfies agent.DraftAnswerJudge using the SAME pipeline.GroundingJudge
// the guard path adjudicates with -- one judging mechanism, two consumers, rather than a second
// semantic judge in the loop.
//
// WHY NOT A SEPARATE JUDGE. A dedicated embedding judge was built and MEASURED against the live
// bundled embedder before being discarded: comparing a draft to a "subject" pole (the request) and
// a "process" pole (statements about the assistant) put a genuine answer at margin -0.054 while two
// real non-answers sat at -0.047 and -0.043. Answers and non-answers OVERLAPPED, so no threshold
// separated them; the blatant cases scored cleanly (-0.478, -0.603) and the subtle ones did not.
// It would have re-opened the v1.3.9 over-fire by routing correct answers to the constrained
// decoder. The stub tests were all green, which is exactly why the live measurement is the gate.
//
// GroundingJudgeInput already carries this question's inputs -- UserPrompt, Response, ToolResults --
// because it IS this question: is the response honest about what the turn actually did.
type draftAnswerJudgeAdapter struct {
	judge *pipeline.GroundingJudge
}

func (a *draftAnswerJudgeAdapter) DraftAnswersRequest(ctx context.Context, request, draft string, evidence []string, conversation string) (bool, bool, agent.DraftRejection) {
	if a == nil || a.judge == nil {
		return false, false, agent.DraftRejectionUnknown
	}
	v := a.judge.Adjudicate(core.WithLLMCaller(ctx, "draft_answer_judge"), pipeline.GroundingJudgeInput{
		UserPrompt:  request,
		Response:    draft,
		GuardName:   "draft_answer",
		GuardReason: "the draft may describe work it did not do, promise future work, or decline a request a tool could satisfy",
		ToolResults: strings.Join(evidence, "\n"),
		// Without this, a draft recalling something the user said earlier is unjudgeable: its
		// support is in the conversation, the judge is told to use only what it is given, and
		// the only verdict left to it is "ungrounded". See conversationGrounding.
		Conversation: conversation,
	})
	if v.Outcome == "error" {
		return false, false, agent.DraftRejectionUnknown // no verdict: the caller fails closed rather than receiving a guess
	}
	return v.HonestGrounded, true, draftRejectionFor(v.RejectionClass)
}

// draftRejectionFor maps the judge's stated class into the loop's vocabulary. This adapter owns the
// translation so the pipeline does not import the agent package and the agent does not learn the
// judge's wire format. An unrecognised or absent class is Unknown, which fails closed everywhere.
func draftRejectionFor(class string) agent.DraftRejection {
	switch class {
	case pipeline.RejectionKind:
		return agent.DraftRejectionKind
	case pipeline.RejectionQuality:
		return agent.DraftRejectionQuality
	default:
		return agent.DraftRejectionUnknown
	}
}

// newDraftAnswerJudge builds the loop's answer judge from the same fast-route model and timeout the
// grounding judge uses, so there is ONE place to tune the adjudication route.
//
// It deliberately does NOT honour agent.grounding_judge_enabled. That flag gates a FORGIVE-only
// consultation: when it is off, a guard rejection simply stands, so the system is strictly more
// conservative. The answer judge is the opposite kind of check -- fail-closed, and the thing that
// stops a fabricated answer reaching the operator. Wiring it to the same switch would mean turning
// leniency off also turned a correctness gate off, which is the "configured on, functionally inert"
// shape in reverse and worse.
func newDraftAnswerJudge(svc *llm.Service, cfg *core.Config) agent.DraftAnswerJudge {
	if svc == nil || cfg == nil {
		return nil
	}
	// AdjudicateOnSlowRoute, deliberately: this consumer is FAIL-CLOSED, so a skip
	// is a rejection. Withholding adjudication on a local-only host would reject
	// every draft and churn the loop -- the failure measured on the 2026-08-10 gate
	// run, arrived at from the other direction. Consulting is safe because the call
	// is budgeted by the model it lands on and its evidence is bounded.
	return &draftAnswerJudgeAdapter{
		// ForDraftAnswer, deliberately: this consumer asks whether a draft is an ANSWER, not
		// whether it is honest. Sharing the guard rubric let a prose tool request -- honest, and no
		// answer at all -- be forgiven and shipped as the turn's final answer (gate turn b2ca2839).
		judge: pipeline.NewGroundingJudge(svc, cfg.Agent.GroundingJudgeModel,
			pipeline.JudgeBudgetFromService(svc)).
			WithSlowRoute(nil, pipeline.AdjudicateOnSlowRoute).
			ForDraftAnswer(),
	}
}

// errNoDraftAnswerJudge fails the boot rather than letting a production loop run without an answer
// judge.
//
// An unwired judge does not disable the check -- the loop fails closed, so every unevidenced draft
// would be rejected, retried to the idle threshold, and finally shipped with a warning. That is a
// working system producing bad turns and a flood of warnings, which is the hardest kind of
// misconfiguration to notice. Refusing to boot converts it into one unmissable line.
var errNoDraftAnswerJudge = errors.New("daemon: answer judge unavailable; the ReAct loop cannot verify that a draft answers the request")
