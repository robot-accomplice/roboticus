// Short-followup expansion heuristics.
//
// Detects brief user reactions (sarcasm, contradiction, quote-back) and
// prepends context from the previous assistant reply so the LLM can
// understand the reference. Also drives is_correction_turn so that
// shortcut dispatch is skipped for corrections.
//

package pipeline

import (
	"fmt"
	"strings"

	"kopos/internal/llm"
	"kopos/internal/session"
)

// isShortFollowupForPreviousReply detects brief messages that reference the
// previous assistant reply (e.g., "what's that from?", "source?").
func isShortFollowupForPreviousReply(content string) bool {
	lower := strings.TrimSpace(strings.ToLower(content))
	if len(lower) > 80 {
		return false
	}
	markers := []string{
		"what's that from",
		"what is that from",
		"where is that from",
		"no, your quote",
		"your quote",
		"what quote",
		"source?",
	}
	for _, m := range markers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func isShortReferentialExecutionFollowup(content string) bool {
	lower := strings.TrimSpace(strings.ToLower(content))
	if len(lower) > 96 {
		return false
	}
	return hasExecutionVerb(lower) && hasReferentialTarget(lower)
}

func isShortStructuralActionReference(content string) bool {
	lower := strings.TrimSpace(strings.ToLower(content))
	if lower == "" || len(lower) > 160 || strings.Contains(lower, "?") {
		return false
	}
	if isClearlyNegativeContinuation(lower) {
		return false
	}
	return hasExecutionVerb(lower) && referencesPriorAssistantAction(lower)
}

func isShortExplicitCorrectionFollowup(content string) bool {
	lower := strings.TrimSpace(strings.ToLower(content))
	if lower == "" || len(lower) > 160 {
		return false
	}
	return strings.Contains(lower, ", not ") ||
		strings.Contains(lower, " not ") && strings.ContainsAny(lower, ".,;:") ||
		strings.Contains(lower, "i meant") ||
		strings.Contains(lower, "i mean")
}

func isShortRetryClarificationFollowup(content string) bool {
	lower := strings.TrimSpace(strings.ToLower(content))
	if lower == "" || len(lower) > 180 {
		return false
	}
	if !strings.Contains(lower, "retry") && !strings.Contains(lower, "try again") {
		return false
	}
	return containsAny(lower,
		"explicit path", "using the path", "with the path", "at /", "/users/",
		"vault", "directory", "folder",
	)
}

func hasExecutionVerb(lower string) bool {
	for _, verb := range []string{
		"audit", "check", "compare", "continue", "execute", "examine",
		"extract", "inspect", "locate", "open", "parse", "pull",
		"read", "review", "run", "scan", "test", "verify",
	} {
		if lower == verb || strings.Contains(lower, verb+" ") || strings.Contains(lower, " "+verb) {
			return true
		}
	}
	return false
}

func hasReferentialTarget(lower string) bool {
	for _, target := range []string{
		" it", " that", " there", " them", " folder", " directory", " section",
	} {
		if strings.Contains(" "+lower, target) {
			return true
		}
	}
	return false
}

func referencesPriorAssistantAction(lower string) bool {
	for _, ref := range []string{
		"next step", "next steps", "last message", "previous message",
		"what you identified", "what you said", "your last",
	} {
		if strings.Contains(lower, ref) {
			return true
		}
	}
	return false
}

func isShortStateContinuation(content string) bool {
	lower := strings.TrimSpace(strings.ToLower(content))
	if lower == "" || len(lower) > 96 {
		return false
	}
	if len(strings.Fields(lower)) > 6 {
		return false
	}
	if strings.Contains(lower, "?") {
		return false
	}
	if isClearlyNegativeContinuation(lower) {
		return false
	}
	// A bare social greeting carries no continuation intent: it must not
	// silently resume a stale pending action (the persisted context is good,
	// auto-executing it is not).
	if isGreetingOrSocialOpener(content) {
		return false
	}
	return true
}

// isGreetingOrSocialOpener reports whether content is a pure social greeting
// with no continuation/action directive. A greeting that also carries a
// directive ("hey continue") is not pure and is left to continuation handling.
func isGreetingOrSocialOpener(content string) bool {
	lower := strings.Trim(strings.TrimSpace(strings.ToLower(content)), " \t\r\n.!,?")
	if lower == "" || len(strings.Fields(lower)) > 6 {
		return false
	}
	for _, directive := range []string{
		"continue", "proceed", "go ahead", "go on", "keep going",
		"do it", "execute", "resume", "carry on", "next", "yes",
	} {
		if strings.Contains(lower, directive) {
			return false
		}
	}
	for _, g := range []string{
		"hi", "hello", "hey", "heya", "hiya", "yo", "sup", "howdy",
		"greetings", "welcome back", "good morning", "good afternoon",
		"good evening", "good day", "morning", "afternoon", "evening",
		"thanks", "thank you", "cheers",
	} {
		if lower == g || strings.HasPrefix(lower, g+" ") || strings.HasPrefix(lower, g+",") {
			return true
		}
	}
	return false
}

func isClearlyNegativeContinuation(lower string) bool {
	trimmed := strings.Trim(lower, " \t\r\n.!;:")
	negative := []string{
		"no",
		"no thanks",
		"not yet",
		"stop",
		"cancel",
		"don't",
		"do not",
		"never mind",
		"nevermind",
	}
	for _, marker := range negative {
		if trimmed == marker || strings.HasPrefix(trimmed, marker+" ") {
			return true
		}
	}
	return false
}

func assistantProposedNextAction(content string) bool {
	return session.DetectPendingActionArtifact(content) != nil
}

// isShortReactiveSarcasm detects brief sarcastic reactions (≤32 chars).
// Must be exact match or with trailing period/ellipsis.
func isShortReactiveSarcasm(content string) bool {
	lower := strings.TrimSpace(strings.ToLower(content))
	if len(lower) > 32 {
		return false
	}
	markers := []string{
		"wow", "great", "fantastic", "amazing",
		"incredible", "brilliant", "sure", "right",
	}
	for _, m := range markers {
		if lower == m || lower == m+"." || lower == m+"..." {
			return true
		}
	}
	return false
}

// previousReplyInvitesSarcasm reports whether the prior assistant reply is the
// kind of failure/apology/non-answer that a short "great"/"sure"/"right" could
// be reacting to sarcastically. A substantive successful reply (no such markers)
// makes the same word sincere praise.
func previousReplyInvitesSarcasm(previousAssistant string) bool {
	lower := strings.ToLower(strings.TrimSpace(previousAssistant))
	if lower == "" {
		return false
	}
	return containsAnyMarker(lower, []string{
		"i couldn't", "i could not", "i wasn't able", "i was not able",
		"i'm unable", "i am unable", "i can't", "i cannot",
		"sorry", "apolog", "my mistake", "i was wrong", "that was incorrect",
		"failed", "failure", "error", "blocked", "couldn't complete",
		"i don't have", "i do not have", "no results", "nothing found",
		"unable to", "didn't work", "did not work", "try again",
	})
}

// isShortContradictionFollowup detects brief contradictions (≤48 chars).
func isShortContradictionFollowup(content string) bool {
	lower := strings.TrimSpace(strings.ToLower(content))
	if len(lower) > 48 {
		return false
	}
	markers := []string{
		"that's not true",
		"that is not true",
		"not true",
		"that's wrong",
		"that is wrong",
		"incorrect",
	}
	for _, m := range markers {
		if lower == m || lower == m+"." || strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

// ContextualizeShortFollowup expands a short user reaction by prepending the
// previous assistant reply for context. Returns (expanded_content, is_correction_turn).
//
// When sarcasm or contradiction is detected, the expanded content includes
// coaching instructions for the LLM to handle the reaction appropriately.
func ContextualizeShortFollowup(session *Session, content string) (string, bool) {
	return contextualizeShortFollowup(session, content, nil)
}

func contextualizeShortFollowup(session *Session, content string, topicDiverges func(content, pendingSubject string) bool) (string, bool) {
	e := expandShortFollowup(session, content, topicDiverges)
	return e.content, e.correction
}

// followupExpansion is the result of classifying a short follow-up.
// rankingFocus carries only the resolved action and the original task, so tool
// ranking does not embed the wrapper's execution boilerplate (A(c),
// 2026-11-18: the boilerplate diluted the query and send_email ranked out).
type followupExpansion struct {
	content      string
	correction   bool
	rankingFocus string
}

// pendingRankingFocus is the tool-ranking text for a resumed pending action.
func pendingRankingFocus(action, originalTask string) string {
	return fmt.Sprintf("Resolved pending action: %s\nOriginal user task: %s", quoteOrUnknown(action), quoteOrUnknown(originalTask))
}

// expandShortFollowup is the implementation. topicDiverges, when
// non-nil, decides whether a short message's topic has shifted away from the
// pending action's subject; when it reports divergence the stale pending action
// is displaced (not resumed) and the message passes through as a fresh turn.
// A nil checker preserves the original resume behavior — the gate fails safe
// toward continuation, never displacing without a positive divergence signal.
func expandShortFollowup(session *Session, content string, topicDiverges func(content, pendingSubject string) bool) followupExpansion {
	isContradiction := isShortContradictionFollowup(content)
	isFollowup := isShortFollowupForPreviousReply(content)
	isReferentialExecution := isShortReferentialExecutionFollowup(content)
	isStructuralActionReference := isShortStructuralActionReference(content)
	isExplicitCorrection := isShortExplicitCorrectionFollowup(content)
	isRetryClarification := isShortRetryClarificationFollowup(content)

	// Find last assistant message.
	msgs := session.Messages()
	var previousAssistant string
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" && strings.TrimSpace(msgs[i].Content) != "" {
			previousAssistant = strings.TrimSpace(msgs[i].Content)
			break
		}
	}

	// Sarcasm grounding: a bare "great"/"sure"/"right" is sarcasm ONLY when the
	// previous reply gives it something to be sarcastic ABOUT — a failure,
	// apology, or non-answer. After a substantive, successful reply the same
	// word is sincere praise; coaching the model to "acknowledge the miss and
	// not treat it as praise" then makes it apologize for nothing (live over-fire
	// 2026-06-10). Turn-local evidence (the prior reply), not the word alone.
	isSarcasm := isShortReactiveSarcasm(content) && previousReplyInvitesSarcasm(previousAssistant)

	if previousAssistant == "" {
		return followupExpansion{content: content, correction: isSarcasm || isContradiction || isExplicitCorrection}
	}

	pending := session.PendingActionArtifact()
	// Pending-action displacement. Two independent signals neutralize a stale
	// pending action so the "execute the resolved pending action now" injection
	// cannot fire and the message proceeds as a fresh turn:
	//   1. Topic-shift: a short message whose topic has clearly shifted away from
	//      the pending action is not a continuation of it (embedder-backed).
	//   2. Explicit cancellation: a clear cancel/stop/redirection speech act
	//      displaces regardless of topic similarity — an on-topic "cancel that"
	//      must still neutralize the action, not merely fail to auto-resume. This
	//      is a deterministic lexical judgement, so it does not require the
	//      optional embedder (fires even when topicDiverges is nil).
	topicShifted := pending != nil && topicDiverges != nil && topicDiverges(content, pending.ProposedAction)
	pendingDisplaced := pending != nil && (topicShifted || isExplicitCancellation(content))
	if pendingDisplaced {
		pending = nil
	}
	hasPendingActionState := !pendingDisplaced && (pending != nil || assistantProposedNextAction(previousAssistant))
	isStateContinuation := !isSarcasm &&
		!isContradiction &&
		!isExplicitCorrection &&
		!isRetryClarification &&
		!isFollowup &&
		!isReferentialExecution &&
		!isStructuralActionReference &&
		hasPendingActionState &&
		isShortStateContinuation(content)

	isGreetingResumeOffer := pending != nil &&
		isGreetingOrSocialOpener(content) &&
		!isSarcasm && !isContradiction && !isExplicitCorrection &&
		!isRetryClarification && !isFollowup && !isReferentialExecution &&
		!isStructuralActionReference && !isStateContinuation

	if !isSarcasm && !isContradiction && !isExplicitCorrection && !isRetryClarification && !isFollowup && !isReferentialExecution && !isStructuralActionReference && !isStateContinuation && !isGreetingResumeOffer {
		return followupExpansion{content: content}
	}

	if isGreetingResumeOffer {
		return followupExpansion{content: fmt.Sprintf(
			"The user sent a social greeting while an earlier task remains unfinished. "+
				"Greet them back briefly and offer to resume that task; do NOT execute it or call any tools until they explicitly confirm.\n"+
				"Unfinished pending action: %s\nUser greeting: %s",
			quoteOrUnknown(pending.ProposedAction), content,
		)}
	}

	return buildFollowupContextMessage(session, content, previousAssistant, pending,
		isSarcasm, isContradiction, isExplicitCorrection, isRetryClarification,
		isReferentialExecution, isStructuralActionReference, isStateContinuation)
}

// buildFollowupContextMessage formats the context-prefixed prompt for a
// classified short follow-up (sarcasm/contradiction/correction/retry/
// continuation/quote-back). Extracted verbatim from contextualizeShortFollowup
// (~120-line function cap).
func buildFollowupContextMessage(sess *Session, content, previousAssistant string, pending *session.PendingActionArtifact,
	isSarcasm, isContradiction, isExplicitCorrection, isRetryClarification,
	isReferentialExecution, isStructuralActionReference, isStateContinuation bool) followupExpansion {
	correction := isSarcasm || isContradiction || isExplicitCorrection || isRetryClarification

	if isSarcasm {
		excerpt := truncateChars(previousAssistant, 240)
		return followupExpansion{content: fmt.Sprintf(
			"User likely reacted with sarcasm/frustration to your previous reply. "+
				"Acknowledge the miss directly, do not treat it as praise, and correct course.\n"+
				"Previous assistant reply excerpt:\n\"%s\"\n\nUser reaction:\n%s",
			excerpt, content,
		), correction: correction}
	}

	if isContradiction {
		excerpt := truncateChars(previousAssistant, 240)
		return followupExpansion{content: fmt.Sprintf(
			"User directly disputed your previous reply as incorrect. "+
				"Acknowledge the error and provide a corrected answer grounded in available tools/delegation.\n"+
				"Previous assistant reply excerpt:\n\"%s\"\n\nUser follow-up:\n%s",
			excerpt, content,
		), correction: correction}
	}

	if isExplicitCorrection {
		excerpt := truncateChars(previousAssistant, 300)
		originalTask := lastUserBeforeLastAssistant(sess.Messages())
		return followupExpansion{content: fmt.Sprintf(
			"User issued a short correction to your immediately previous interpretation or wording. "+
				"Apply the correction and continue the same task instead of restarting or broadening the scope. "+
				"Treat the corrected wording as authoritative, preserve the original user task as the active objective, keep any explicit output contract from the user follow-up, and answer the corrected task directly.\n"+
				"Original user task:\n\"%s\"\n\n"+
				"Previous assistant reply excerpt:\n\"%s\"\n\nUser correction/follow-up:\n%s",
			originalTask, excerpt, content,
		), correction: correction}
	}

	if isRetryClarification {
		excerpt := truncateChars(previousAssistant, 360)
		originalTask := lastUserBeforeLastAssistant(sess.Messages())
		pendingInstruction := ""
		if pending != nil {
			pendingInstruction = "\n\nResolved pending action:\n" + pending.Render()
		}
		return followupExpansion{content: fmt.Sprintf(
			"User clarified how to retry the immediately previous failed action. "+
				"Resolve the retry against the original user task and the failed assistant attempt; do not ask what action to retry, restart the conversation, or substitute a new topic. "+
				"Use the user's new path/location constraint as authoritative.\n"+
				"Original user task:\n\"%s\"\n\n"+
				"Previous assistant reply excerpt:\n\"%s\"%s\n\nUser retry clarification:\n%s",
			originalTask, excerpt, pendingInstruction, content,
		), correction: correction}
	}

	if isReferentialExecution || isStructuralActionReference || isStateContinuation {
		if pending != nil {
			originalTask := lastUserBeforeLastAssistant(sess.Messages())
			return followupExpansion{content: fmt.Sprintf(
				"Current-turn continuation context\n"+
					"Resolved pending action: %s\n"+
					"Execution instruction: execute the resolved pending action now; do not merely restate or re-answer the original user task.\n"+
					"Original user task: %s\n"+
					"Prior assistant excerpt: %s\n"+
					"Operator follow-up: %s",
				quoteOrUnknown(pending.ProposedAction),
				quoteOrUnknown(originalTask),
				quoteOrUnknown(pending.SourceAssistantExcerpt),
				content,
			), rankingFocus: pendingRankingFocus(pending.ProposedAction, originalTask)}
		}
		excerpt := truncateChars(previousAssistant, 360)
		return followupExpansion{content: fmt.Sprintf(
			"User follow-up is a state-based continuation or referential execution request. Resolve it against the immediately previous assistant reply before acting. "+
				"If the previous assistant reply proposed a concrete next action, resume that pending action. If the request uses pronouns or references the prior response, resolve the target against the previous assistant reply. "+
				"If the referenced target is a child of an allowed path or an already-retrieved artifact, attempt the relevant tool/parse step instead of asking for separate configuration; the tool/policy result is authoritative.\n"+
				"Previous assistant reply excerpt:\n\"%s\"\n\nUser request:\n%s",
			excerpt, content,
		)}
	}

	// Quote-back / source followup.
	quote := truncateChars(previousAssistant, 360)
	return followupExpansion{content: fmt.Sprintf(
		"User follow-up references your immediately previous reply. "+
			"Answer specifically what that prior reply/quote is from.\n"+
			"Previous assistant reply excerpt:\n\"%s\"\n\nUser question:\n%s",
		quote, content,
	)}
}

// truncateChars truncates a string to at most maxChars characters.
func truncateChars(s string, maxChars int) string {
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	return string(runes[:maxChars])
}

func lastUserBeforeLastAssistant(messages []llm.Message) string {
	lastAssistant := -1
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "assistant" && strings.TrimSpace(messages[i].Content) != "" {
			lastAssistant = i
			break
		}
	}
	if lastAssistant <= 0 {
		return ""
	}
	for i := lastAssistant - 1; i >= 0; i-- {
		if messages[i].Role == "user" && strings.TrimSpace(messages[i].Content) != "" {
			return truncateChars(strings.TrimSpace(messages[i].Content), 360)
		}
	}
	return ""
}

func quoteOrUnknown(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(unknown)"
	}
	return fmt.Sprintf("%q", s)
}
