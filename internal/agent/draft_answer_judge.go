// Code organization: part of package agent, split by responsibility (~500-line cap).

package agent

import (
	"context"
	"strings"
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
