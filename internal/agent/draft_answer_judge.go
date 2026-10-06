// Code organization: part of package agent, split by responsibility (~500-line cap).

package agent

import (
	"context"
	"strings"
	"sync"

	"kopos/internal/llm"
	"kopos/internal/session"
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
	//
	// conversation carries the turns leading up to this one. It is a SECOND grounding channel
	// alongside evidence, and it is not optional: a draft that recalls something the user said
	// earlier is grounded by the conversation and by nothing else, so a judge holding only
	// evidence has no way to reach any verdict but "ungrounded". See conversationGrounding.
	DraftAnswersRequest(ctx context.Context, request, draft string, evidence []string, conversation string) (answers bool, known bool)
}

// draftIsSupportedAnswer decides whether a draft may stand as the turn's answer.
//
// Composition, in the order that keeps each goal:
//
//  1. Judge available => ASK, and abide by the verdict. The judge receives this turn's successful
//     tool outputs as evidence, so "the form is submitted, confirmation A-4471" is affirmed on its
//     meaning, WITH the work in hand - the over-fire guard is the judge being properly informed,
//     not a bypass around it.
//  2. No verdict (judge undecided or none wired) => fall back to evidence. Work happened and
//     nothing can say whether the draft reports it, so the draft is trusted rather than re-routed.
//  3. No verdict and no evidence => NOT supported. Fails closed: an unavailable judge is not a
//     licence to finalize an unevidenced draft.
//
// WHY EVIDENCE NO LONGER OVERRIDES A VERDICT (turn 8a121094, 2026-08-10). Arm 1 used to be
// "toolResultCount>0 => TRUST", returning before the judge was reached. Every draft that needs
// rescuing arrives mid-execution, so that arm switched the constrained router off in exactly the
// situation it exists for: the turn re-emitted "Assistant content: [assistant message]\nAssistant
// requested tool browser_read_page with arguments {}." behind 13 successful tool results, the
// router stood down five times, the finalizer rejected the draft four times with no power to fix
// it, and the loop churn-terminated at 72s. An evidence COUNT cannot tell a report of work from a
// description of work never done; that is a question about meaning, and this file's whole premise
// is that such questions go to the judge. Over-fire stays closed by two independent gates: the
// judge holds the evidence when it answers, and the router's own DIRECT_ANSWER decision keeps the
// model's draft when no tool is warranted.
func draftIsSupportedAnswer(ctx context.Context, judge DraftAnswerJudge, session *Session, request, draft string) bool {
	supported, _ := draftSupportBasis(ctx, judge, session, request, draft)
	return supported
}

// Support basis values. These name WHICH of the three composition arms decided, which is the
// part an RCA cannot infer from the verdict alone.
const (
	draftBasisEmpty          = "empty_draft"     // no draft to support
	draftBasisJudgeAnswers   = "judge_answers"   // judge said yes
	draftBasisJudgeRejects   = "judge_rejects"   // judge said no
	draftBasisJudgeUndecided = "judge_undecided" // judge had no basis, no evidence; fails closed
	draftBasisNoJudge        = "no_judge"        // none wired, no evidence; fails closed
	// The draft IS the operator's reply-only literal; no judge may overrule the contract.
	draftBasisLiteralContract = "literal_contract"
	// Evidence decides only where there is no verdict to defer to.
	draftBasisEvidenceNoJudge   = "evidence_no_judge"
	draftBasisEvidenceUndecided = "evidence_judge_undecided"
)

// draftSupportBasis is draftIsSupportedAnswer plus the arm that decided it.
//
// The basis exists because the verdict alone is ambiguous in the one direction that matters. Turn
// 8a121094 recorded five littlelamb_skipped_adequate_draft events reporting "the model already
// produced a substantive direct answer" on a draft the judge rejected four times in the same turn.
// The events did not contradict each other: the skip was decided by arm 1 on toolResultCount>0 and
// the judge was never asked, but nothing in recorded state said so, so the trail read as two judges
// disagreeing. A diagnostic that cannot distinguish "judged adequate" from "not judged at all"
// shares the blind spot of the defect it is meant to expose.
func draftSupportBasis(ctx context.Context, judge DraftAnswerJudge, session *Session, request, draft string) (bool, string) {
	if strings.TrimSpace(draft) == "" {
		return false, draftBasisEmpty
	}
	if draftIsReplyOnlyLiteral(session, draft) {
		return true, draftBasisLiteralContract
	}
	if judge == nil {
		if toolResultCount(session) > 0 {
			return true, draftBasisEvidenceNoJudge
		}
		return false, draftBasisNoJudge
	}
	answers, known := judge.DraftAnswersRequest(ctx, request, draft, successfulToolOutputs(session), conversationGrounding(session))
	if !known {
		if toolResultCount(session) > 0 {
			return true, draftBasisEvidenceUndecided
		}
		return false, draftBasisJudgeUndecided
	}
	if !answers {
		return false, draftBasisJudgeRejects
	}
	return true, draftBasisJudgeAnswers
}

// draftMayStandAsAnswer decides whether a draft may be RETURNED to the operator as the turn's
// answer. Same judge as draftIsSupportedAnswer; the two now differ only in what they do when there
// is NO verdict.
//
// The router can act on a non-answer, so where nothing can judge the draft it prefers the model's
// own text over a re-route and lets this turn's evidence stand in for a verdict.
//
// The finalizer is the last exit, so an unjudged draft may not take it: no judge or no verdict
// means the draft does not stand, and evidence is never an excuse. Turn 054fe3b7 ran SIXTEEN
// successful tool calls behind a draft that described a tool call it never made, and reached the
// operator through a terminal path.
func draftMayStandAsAnswer(ctx context.Context, judge DraftAnswerJudge, session *Session, request, draft string) bool {
	if draftIsReplyOnlyLiteral(session, draft) {
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("draft_accepted_as_reply_only_literal", "info",
				"draft accepted without the answer judge: it is the operator's reply-only literal",
				"The operator asked for one literal as the whole reply and the draft is that literal, so it answers the request by definition. The judge was not asked; this event is how a reader tells that apart from a judged draft.",
				map[string]any{"literal": session.ReplyOnlyLiteral()},
			)
		}
		return true
	}
	if strings.TrimSpace(draft) == "" || judge == nil {
		return false
	}
	answers, known := judge.DraftAnswersRequest(ctx, request, draft, successfulToolOutputs(session), conversationGrounding(session))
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

func (m *memoizingJudge) DraftAnswersRequest(ctx context.Context, request, draft string, evidence []string, conversation string) (bool, bool) {
	key := memoKey(draft)
	m.mu.Lock()
	if m.decided && m.draft == key {
		answers, known := m.answers, m.known
		m.mu.Unlock()
		return answers, known
	}
	m.mu.Unlock()

	answers, known := m.inner.DraftAnswersRequest(ctx, request, draft, evidence, conversation)

	m.mu.Lock()
	m.draft, m.decided, m.answers, m.known = key, true, answers, known
	m.mu.Unlock()
	return answers, known
}

// memoKey normalizes the draft the memo is keyed on, so one turn cannot hold two verdicts about the
// same content.
//
// Keying on the raw bytes meant a re-wording defeated the memo, and the judge was asked again and
// answered differently: on 2026-08-12 turn 218738ab rejected "Two." for "no explanation or context"
// (against a prompt that said "One word.") and accepted the same answer moments later in the SAME
// turn. Two verdicts for one question is precisely what memoizing exists to prevent, and it makes
// the loop's behaviour unreproducible from recorded state.
//
// Whitespace only, deliberately: this is a determinism key, not a semantic comparison. Collapsing
// meaning here would be a phrase-matcher by another name.
func memoKey(draft string) string {
	return strings.Join(strings.Fields(draft), " ")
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
// because there was nothing to replace it with. The event's PROSE is derived from it
// (draft_rejection_disposition.go) so the sentence a reader sees and the field beside it cannot
// describe two different outcomes.
func (l *Loop) recordDraftRejectedAsAnswer(ctx context.Context, session *Session, turn int, draft string, disposition draftDisposition) {
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	l.mu.Lock()
	noOps := l.noOpCount
	l.mu.Unlock()
	narrative := narrativeFor(disposition)
	obs.RecordEvent("draft_rejected_as_answer", "warning",
		narrative.summary,
		narrative.detail,
		map[string]any{
			"turn":           turn,
			"disposition":    string(disposition),
			"judge_wired":    l.draftJudge != nil,
			"draft_len":      len(draft),
			"draft":          loopContentSnippet(draft, 500),
			"tool_results":   toolResultCount(session),
			"no_op_count":    noOps,
			"idle_threshold": l.config.IdleThreshold,
		})
}

// rememberRejectedDraft keeps this turn's last rejected draft in memory, but ONLY when the judge
// that rejected it was not independently routed, so a terminal path still has a candidate answer to
// decide about.
//
// WHY THE ROUTE DECIDES THIS. A judge with no pinned model takes the router's default, which is the
// route that just produced the draft: the model marks its own work. That is not an independent
// check, and treating its rejection as binding lets one instrument both write an answer and destroy
// it. Measured 2026-08-12: self-adjudicating, it rejected "Blue." for "Name a color." as a "bare
// restatement of the task" and "The sum of 2+2 is 4." as "describes calculation instead of just
// providing the sum", and 4-5 of 9 soak turns reached the operator as "I wasn't able to produce an
// answer" with a correct answer discarded behind each one.
//
// An INDEPENDENTLY ROUTED judge keeps its full authority: nothing is retained, and its rejection
// stands. The rule narrows to exactly the case where the verdict is not evidence.
//
// think discarding a rejected draft is right WHILE the loop can still act: it returns ActionNoOp and
// retries with tools live, and committing the draft would let a later terminal path read it back as
// the turn's answer. But "discarded" was total, so a turn whose EVERY draft was rejected reached
// finalizeContent holding nothing, and finalizeContent's own policy for exactly that case could not
// run. See finalizeContent for the decision this feeds.
//
// In memory for the turn only, never persisted and never added to the session: a rejected draft
// still must not be readable back as a committed assistant message. The Loop is constructed per
// RunLoop call (daemon_adapters_execution.go), so this is per-turn state, not shared across the
// concurrent sessions of a burst.
func (l *Loop) rememberRejectedDraft(draft string) {
	if l.config.JudgeIndependentlyRouted || strings.TrimSpace(draft) == "" {
		return
	}
	l.mu.Lock()
	l.rejectedDraft = draft
	l.mu.Unlock()
}

// selfAdjudicatedRetryUsed reports whether this turn has already spent its one recovery pass on a
// self-adjudicating judge's rejection, marking it spent on the first call.
//
// One pass, because the two outcomes are asymmetric and both are measured. A first retry genuinely
// recovers: when the draft really is scaffolding, the second pass returns a real answer. Further
// retries are the same model re-judging its own re-worded output, and on the 2026-08-13 release soak
// that produced 61 forced retries, 38 same_route_no_progress terminations across 76 turns, and a
// judge consuming 26% of all model time -- with the answer no better for it.
func (l *Loop) selfAdjudicatedRetryUsed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	used := l.selfAdjudicatedRetries > 0
	l.selfAdjudicatedRetries++
	return used
}

// lastRejectedDraft returns this turn's last retained rejected draft, or "" when none was retained.
func (l *Loop) lastRejectedDraft() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rejectedDraft
}

// maxConversationGroundingBytes bounds how much conversation one adjudication reads.
//
// A bound on COST, like maxJudgePromptBytes at the judge itself: the question is whether the draft
// is supported by something the conversation established, which needs the recent exchange, not an
// unbounded transcript. The judge bounds the assembled prompt again as a backstop.
const maxConversationGroundingBytes = 4096

// conversationGrounding renders the turns leading up to this one, MOST RECENT FIRST-KEPT, as the
// second grounding channel the judge needs.
//
// WHY THIS EXISTS. The judge is told "Use ONLY the provided grounding", and was handed the request,
// the draft, and this turn's tool output. A recall answer calls no tool, so its evidence is empty
// and its support sits entirely in the conversation -- which the judge could not see. On the
// 2026-08-12 adversarial soak the model answered with the stored codename, correctly and in full,
// and the judge ruled it "asserts a particular remembered codename
// without any supporting evidence that it was actually provided earlier". The judge was right about
// what it held. It was never shown the turn where the user said the codename.
//
// The tail is kept rather than the head because support for a recall is usually recent, and because
// dropping the oldest turns is the truncation a reader would make.
func conversationGrounding(session *Session) string {
	if session == nil {
		return ""
	}
	msgs := session.Messages()
	var kept []string
	used := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		line := m.Role + ": " + m.Content
		if used+len(line) > maxConversationGroundingBytes {
			break
		}
		used += len(line)
		kept = append(kept, line)
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return strings.Join(kept, "\n")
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

// draftIsReplyOnlyLiteral reports whether the draft IS the literal the operator demanded as the
// whole reply on this turn. Such a draft answers the request by definition, so both compositions
// accept it before the judge is asked. Turn 47e6e5e5 is why: the operator asked for only READY, the
// first draft was READY, and the judge, reasoning about the previous turn's question, rejected it.
// The model then drifted and the framework had to author the answer. A draft that only CONTAINS
// the literal is not the literal and still goes to the judge.
func draftIsReplyOnlyLiteral(sess *Session, draft string) bool {
	return sess != nil && session.MatchesReplyOnlyLiteral(draft, sess.ReplyOnlyLiteral())
}
