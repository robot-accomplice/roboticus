// Code organization: part of package agent, split by responsibility (~500-line cap).

package agent

import (
	"context"
	"strings"
	"sync"

	"roboticus/internal/llm"
)

// DraftAnswerJudge answers ONE question: is this draft a substantive answer to what was asked,
// given the evidence this turn produced?
//
// WHY THIS EXISTS. Three phrase-matchers used to approximate that question by enumerating
// vocabulary: a placeholder list ("[assistant message]", "[agent]"), a promissory-prefix list
// ("let me check", "next, i will") and an inability list ("cannot access", "unable to fetch").
// An enumeration covers only the phrasings its author imagined, and turn 054fe3b7 walked through
// all three by emitting the placeholder the list already knew about wrapped in one line of prose:
//
//	"Assistant content: [assistant message]\nAssistant requested tool browser_read_page with arguments {}."
//
// That draft described a tool call it never made and finalized as the turn's answer. Adding the
// wrapper to the list would have fixed that one string and nothing else -- the model paraphrases
// for free, and the next wording is already available to it.
//
// The goals the enumeration served are real and are kept, whole:
//
//	scaffolding must never finalize as an answer
//	a false inability denial must not stand when a tool could have satisfied it
//	promissory text ("I will now...") is not a result
//	a SUBSTANTIVE answer backed by real work must never be re-routed (the v1.3.9 over-fire)
//
// The first three are semantic judgements. The project's standing rule is that semantic questions
// are answered by the embedder and the model, never by phrase match, so this is the seam where
// that judgement is asked for -- rather than guessed at from a word list.
type DraftAnswerJudge interface {
	// DraftAnswersRequest reports whether draft substantively answers request. The second
	// return reports whether a judgement could be made at all; false means "no basis", and
	// the caller decides the safe direction rather than being handed a fabricated verdict.
	DraftAnswersRequest(ctx context.Context, request, draft string, evidence []string) (answers bool, known bool)
}

// draftIsSupportedAnswer decides whether a draft may stand as the turn's answer.
//
// Composition, in the order that keeps each goal:
//
//  1. Successful tool evidence this turn => TRUST. This is the over-fire guard: a correct
//     summarising answer ("the form is submitted, confirmation A-4471") carries no token derivable
//     from tool output, so any evidence-derivation test would wrongly re-route it. Work happened;
//     the draft is the report of it.
//  2. No evidence, judge available => ask. Scaffolding, promises and false denials all fail this
//     question on their meaning rather than their wording.
//  3. No evidence, no judge => NOT supported. Fails closed: an unavailable judge is not a licence
//     to finalize an unevidenced draft, and a loop wired without one should behave visibly, not
//     silently degrade.
func draftIsSupportedAnswer(ctx context.Context, judge DraftAnswerJudge, session *Session, request, draft string) bool {
	if strings.TrimSpace(draft) == "" {
		return false
	}
	if toolResultCount(session) > 0 {
		return true
	}
	if judge == nil {
		return false
	}
	answers, known := judge.DraftAnswersRequest(ctx, request, draft, successfulToolOutputs(session))
	if !known {
		return false
	}
	return answers
}

// draftMayStandAsAnswer decides whether a draft may be RETURNED to the operator as the turn's
// answer. Same judge as draftIsSupportedAnswer, deliberately different composition, because it is
// a different question.
//
// The router asks "should this turn call a tool instead of answering?", and there successful tool
// evidence is decisive: work happened, and a correct summarising answer carries no token derivable
// from the tool output, so trusting evidence is what keeps the v1.3.9 over-fire closed.
//
// The finalizer asks "is this text a real answer?", and there evidence is NOT an excuse. Turn
// 054fe3b7 ran SIXTEEN successful tool calls behind a draft that described a tool call it never
// made. Under the router's composition that draft is "supported" -- correctly, because the turn
// had indeed been working. On the way out it must not be.
func draftMayStandAsAnswer(ctx context.Context, judge DraftAnswerJudge, session *Session, request, draft string) bool {
	if strings.TrimSpace(draft) == "" || judge == nil {
		return false
	}
	answers, known := judge.DraftAnswersRequest(ctx, request, draft, successfulToolOutputs(session))
	if !known {
		return false
	}
	return answers
}

// answerMayStand is the ONE owner of "may this content be returned as this turn's answer".
//
// Two call sites need it, at different points in the loop's life, which is why the decision is
// owned here rather than at either of them:
//
//   - think, while the loop can STILL ACT. A rejected draft returns ActionNoOp, which is the
//     loop's own existing bounded retry (noOpCount against IdleThreshold), so the model gets
//     another pass with tools live instead of the turn shipping a non-answer. No new retry budget
//     is introduced; this is the bound the removed placeholder retry already rode.
//   - finalizeContent, at every terminal path. The deadline, max-turns and idle exits return
//     whatever the last assistant message happens to be, and that message was never adjudicated
//     as an answer by anything. Turn 054fe3b7 reached the operator through an exit of this kind.
//
// The judge itself is asked at most once per draft (see memoizingJudge), so the phases may each ask
// freely.
func (l *Loop) answerMayStand(ctx context.Context, session *Session, content string) bool {
	return draftMayStandAsAnswer(ctx, l.judge(), session, lastUserContent(session), content)
}

// judge returns the loop's judge as an interface value, and returns a TRUE nil when none is wired.
//
// Handing a nil *memoizingJudge straight to a DraftAnswerJudge parameter would produce a non-nil
// interface holding a nil pointer, so every `judge == nil` fail-closed check in this file would
// read false and the compositions would dereference it. That converts "no judge wired" from a
// deliberate fail-closed verdict into a panic -- the exact opposite of the property.
func (l *Loop) judge() DraftAnswerJudge {
	if l.draftJudge == nil {
		return nil
	}
	return l.draftJudge
}

// newMemoizingJudge returns nil when there is nothing to wrap, so an unwired judge stays unwired
// rather than becoming a wrapper around nothing.
func newMemoizingJudge(inner DraftAnswerJudge) *memoizingJudge {
	if inner == nil {
		return nil
	}
	return &memoizingJudge{inner: inner}
}

// memoizingJudge asks the real judge at most once per distinct draft within a run.
//
// It exists because the two compositions above put the IDENTICAL question to the judge -- same
// request, same draft, same evidence -- and differ only in what they do with the answer. Up to four
// phases ask it about one draft: the constrained-router gate, the no-progress detector, the finish
// decision, and the terminal path. The judge is a real inference with its own timeout, so asking it
// four times for one string would quadruple the cost of every turn AND allow four different answers
// to one question, which would make the loop's behaviour unreproducible from recorded state.
//
// Memoizing here rather than in the compositions keeps those compositions pure functions of
// (judge, session, draft), which is what lets the contract tests exercise them directly.
type memoizingJudge struct {
	inner DraftAnswerJudge

	mu      sync.Mutex
	draft   string
	decided bool
	answers bool
	known   bool
}

func (m *memoizingJudge) DraftAnswersRequest(ctx context.Context, request, draft string, evidence []string) (bool, bool) {
	m.mu.Lock()
	if m.decided && m.draft == draft {
		answers, known := m.answers, m.known
		m.mu.Unlock()
		return answers, known
	}
	m.mu.Unlock()

	answers, known := m.inner.DraftAnswersRequest(ctx, request, draft, evidence)

	m.mu.Lock()
	m.draft, m.decided, m.answers, m.known = draft, true, answers, known
	m.mu.Unlock()
	return answers, known
}

// forget drops the remembered verdict. Run calls it per turn: a verdict reached about a draft in an
// earlier turn says nothing about the same words produced against a different request.
func (m *memoizingJudge) forget() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.draft, m.decided = "", false
	m.mu.Unlock()
}

// recordDraftRejectedAsAnswer is the RCA trail for a rejection (Rule 13). Without it the only
// observable effect of a rejected draft is an extra inference, which is indistinguishable from the
// model simply taking another pass -- and that ambiguity is precisely what made turn 054fe3b7 take
// a full session to diagnose. The rejected bytes are recorded, because a summary of a fabrication
// is not evidence of it.
//
// disposition records what was DONE about the rejection, which is the part an RCA needs and cannot
// infer: retried, replaced by tool evidence, replaced by the honest limitation, or shipped anyway
// because there was nothing to replace it with.
func (l *Loop) recordDraftRejectedAsAnswer(ctx context.Context, session *Session, turn int, draft, disposition string) {
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	l.mu.Lock()
	noOps := l.noOpCount
	l.mu.Unlock()
	obs.RecordEvent("draft_rejected_as_answer", "warning",
		"draft was not a substantive answer and was not committed",
		"The answer judge was asked whether this draft answers the request. It did not, so the draft was discarded and the loop retried with tools still live rather than shipping it.",
		map[string]any{
			"turn":           turn,
			"disposition":    disposition,
			"judge_wired":    l.draftJudge != nil,
			"draft_len":      len(draft),
			"draft":          loopContentSnippet(draft, 500),
			"tool_results":   toolResultCount(session),
			"no_op_count":    noOps,
			"idle_threshold": l.config.IdleThreshold,
		})
}

// successfulToolOutputs returns this turn's successful tool outputs, the evidence a draft may
// legitimately be reporting on.
func successfulToolOutputs(session *Session) []string {
	if session == nil {
		return nil
	}
	var out []string
	for _, m := range session.Messages() {
		if m.Role != "tool" {
			continue
		}
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		out = append(out, m.Content)
	}
	return out
}
