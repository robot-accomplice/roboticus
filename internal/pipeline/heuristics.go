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

	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/turntext"
	"roboticus/internal/session"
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
	if turntext.IsClearlyNegativeContinuation(lower) {
		return false
	}
	return hasExecutionVerb(lower) && referencesPriorAssistantAction(lower)
}

func isShortExplicitCorrectionFollowup(content string) bool {
	lower := strings.TrimSpace(strings.ToLower(content))
	if lower == "" || len(lower) > 160 {
		return false
	}
	if isExplicitImperativeInstruction(content) {
		return false
	}
	return strings.Contains(lower, ", not ") ||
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
	return turntext.ContainsAny(lower,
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
	return isShortStateContinuationWithSocial(content, isGreetingOrSocialOpener(content))
}

func isShortStateContinuationWithSocial(content string, isSocial bool) bool {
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
	if turntext.IsClearlyNegativeContinuation(lower) {
		return false
	}
	// A bare social greeting carries no continuation intent: it must not
	// silently resume a stale pending action (the persisted context is good,
	// auto-executing it is not).
	if isSocial {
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
	return turntext.ContainsAnyMarker(lower, []string{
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
	return fmt.Sprintf("Resolved pending action: %s\nOriginal user task: %s", turntext.QuoteOrUnknown(action), turntext.QuoteOrUnknown(originalTask))
}

// expandShortFollowup is the implementation. topicDiverges, when
// non-nil, decides whether a short message's topic has shifted away from the
// pending action's subject; when it reports divergence the stale pending action
// is displaced (not resumed) and the message passes through as a fresh turn.
// A nil checker preserves the original resume behavior — the gate fails safe
// toward continuation, never displacing without a positive divergence signal.
func expandShortFollowup(session *Session, content string, topicDiverges func(content, pendingSubject string) bool) followupExpansion {
	return expandShortFollowupClassified(session, content, topicDiverges, classify.TurnClassification{})
}

// expandShortFollowupClassified is expandShortFollowup with the turn's embedding
// classification. When cl.Classified is true, cl.LeansSocial() replaces the English
// isGreetingOrSocialOpener word list so phatic openers in any language offer to resume
// pending work instead of silently executing it (KOP-24).
func expandShortFollowupClassified(session *Session, content string, topicDiverges func(content, pendingSubject string) bool, cl classify.TurnClassification) followupExpansion {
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
	pendingDisplaced := pending != nil && (topicShifted || turntext.IsExplicitCancellation(content))
	if pendingDisplaced {
		pending = nil
	}
	isSocial := cl.LeansSocial() || (!cl.Classified && isGreetingOrSocialOpener(content))
	hasPendingActionState := !pendingDisplaced && (pending != nil || assistantProposedNextAction(previousAssistant))
	isStateContinuation := !isSarcasm &&
		!isContradiction &&
		!isExplicitCorrection &&
		!isRetryClarification &&
		!isFollowup &&
		!isReferentialExecution &&
		!isStructuralActionReference &&
		hasPendingActionState &&
		isShortStateContinuationWithSocial(content, isSocial)

	isGreetingResumeOffer := pending != nil &&
		isSocial &&
		!isExplicitImperativeInstruction(content) &&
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
			turntext.QuoteOrUnknown(pending.ProposedAction), content,
		)}
	}

	return buildFollowupContextMessage(session, content, previousAssistant, pending,
		isSarcasm, isContradiction, isExplicitCorrection, isRetryClarification,
		isReferentialExecution, isStructuralActionReference, isStateContinuation)
}

var explicitImperativePrefixes = []string{
	"reply ", "answer ", "say ", "respond ", "return ", "output ",
	"list ", "show ", "tell ", "explain ", "describe ", "summarize ",
	"check ", "run ", "write ", "read ", "find ", "search ", "forget ",
	"delete ", "remove ", "update ", "edit ", "create ", "send ",
	"open ", "stop ", "cancel ", "fix ", "build ", "fetch ", "save ",
	"schedule ", "draft ", "remember ", "continue ", "proceed ", "resume ",
}

var politeImperativeLeadIns = []string{
	"please ", "can you ", "could you ", "would you ", "will you ",
	"hey, ", "hi, ", "hello, ", "hey! ", "hi! ", "hello! ",
}

// isExplicitImperativeInstruction reports whether content is a direct command or
// format directive (such as "Reply with one word: confirmed." or "please delete X")
// that must never be hijacked by the social-greeting resume offer even when an
// embedding classifier scores a word inside it close to social prototypes.
func isExplicitImperativeInstruction(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	if hasDirectiveColon(lower) {
		return true
	}
	for range 3 {
		stripped := false
		for _, lead := range politeImperativeLeadIns {
			if strings.HasPrefix(lower, lead) {
				lower = strings.TrimSpace(strings.TrimPrefix(lower, lead))
				stripped = true
				break
			}
		}
		if !stripped {
			break
		}
	}
	for _, p := range explicitImperativePrefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

// hasDirectiveColon reports whether lower contains a colon used as a directive/format
// separator (e.g. "reply with one word: confirmed") rather than an emoticon (":)", ":D")
// or a clock time ("9:30").
func hasDirectiveColon(lower string) bool {
	for i := 0; i < len(lower); i++ {
		if lower[i] != ':' {
			continue
		}
		// Skip clock times like 9:30 or 14:00.
		if i > 0 && i+1 < len(lower) && lower[i-1] >= '0' && lower[i-1] <= '9' && lower[i+1] >= '0' && lower[i+1] <= '9' {
			continue
		}
		// Skip common emoticons like :), :-(, :d, :p, :/, :o.
		if i+1 < len(lower) {
			next := lower[i+1]
			if next == ')' || next == '(' || next == '-' || next == 'd' || next == 'p' || next == '/' || next == 'o' || next == '|' {
				continue
			}
		}
		// Directive colons are preceded by a word character and followed by whitespace or end-of-line.
		if i > 0 && (lower[i-1] >= 'a' && lower[i-1] <= 'z') && (i+1 == len(lower) || lower[i+1] == ' ' || lower[i+1] == '\n') {
			return true
		}
	}
	return false
}
