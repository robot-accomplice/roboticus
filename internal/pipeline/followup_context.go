package pipeline

import (
	"fmt"
	"kopos/internal/llm"
	"kopos/internal/session"
	"strings"
)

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
