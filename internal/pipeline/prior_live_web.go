// Code organization: part of package pipeline, split from turn_policy_context.go.
package pipeline

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/turntext"
)

// maxPriorLiveWebLookback bounds how many DISTINCT prior user turns the
// inheritance walk may examine. Each examined turn can cost one local embed
// call, so this constant is the worst-case embed budget a continuation turn
// adds. Six covers the follow-up shapes seen in practice ("and tomorrow?"
// after a short detour) without letting an old live-web turn reach forward
// across a whole conversation.
const maxPriorLiveWebLookback = 6

// liveWebLean answers whether one prior user turn leans live-web. It is a
// parameter rather than a TurnClassifier because the classifier's test seam
// returns one verdict for every text, so it cannot express "the prior turn
// leans live-web, the current turn does not". The pipeline binds ctx and the
// classifier at the single call site; tests pass a set-membership closure and
// need no embedder.
type liveWebLean func(turn string) bool

// shouldInheritPriorLiveWeb reports whether this turn may inherit an earlier
// turn's live-web routing. It runs BEFORE the walk so a turn that is not a
// continuation pays zero embed calls.
func shouldInheritPriorLiveWeb(content string, sess *Session) bool {
	if sess == nil {
		return false
	}
	// A recorded semantic topic shift breaks inheritance the same way the
	// lexical markers do, extending coverage to paraphrases the
	// signalsTopicChange list misses. Margins are zero when no classifier ran,
	// so this is a no-op for classifier-less callers.
	_, topicShift := sess.TurnClassificationMargins()
	if topicShift >= classify.TurnTopicShiftThreshold {
		return false
	}
	// Semantic continuity (TurnClassifier.LeansPriorContext) extends live-web
	// inheritance to elliptical follow-ups ("what about tomorrow?", "and in
	// Celsius?") that carry none of the lexical correction/dataset keywords (KOP-24).
	if sess.TurnLeansPriorContext() {
		return !signalsTopicChange(content)
	}
	return LooksLikeFreshExternalInfoContinuation(content)
}

// resolvePriorLiveWebTurn walks the session backwards and returns the nearest
// prior user turn that carries a live-web obligation, or "" when none is in
// reach. It stops at the first hit: older turns cannot change the answer, and
// asking about them would spend embed calls for nothing.
func resolvePriorLiveWebTurn(leans liveWebLean, content string, messages []llm.Message) string {
	current := strings.TrimSpace(content)
	skippedCurrent := false
	seen := make(map[string]struct{}, maxPriorLiveWebLookback)
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		if msg.Role != "user" {
			continue
		}
		prior := strings.TrimSpace(msg.Content)
		if prior == "" {
			continue
		}
		// Skip the current turn ONCE. A repeated question has a legitimate
		// earlier instance, and skipping every copy would lose inheritance for
		// it.
		if !skippedCurrent && prior == current {
			skippedCurrent = true
			continue
		}
		if _, ok := seen[prior]; ok {
			continue
		}
		if len(seen) == maxPriorLiveWebLookback {
			return ""
		}
		seen[prior] = struct{}{}
		// A literal URL is the unambiguous web signal. Embedding it would be
		// waste, and the head could still abstain on it.
		if turntext.HasExplicitWebURL(prior) || leans(prior) {
			return prior
		}
	}
	return ""
}

// resolvePriorLiveWebTurnWithStore prefers persisted per-message live-web
// verdicts (KOP-467), falling back to the bounded classifier walk only when
// store is unavailable or encounters a legacy/unclassified NULL row.
func resolvePriorLiveWebTurnWithStore(ctx context.Context, store *db.Store, sessionID, currentMsgID string, leans liveWebLean, content string, messages []llm.Message) string {
	if store != nil && strings.TrimSpace(sessionID) != "" {
		prior, resolved, err := db.FindPriorLiveWebMessage(ctx, store, sessionID, currentMsgID, maxPriorLiveWebLookback)
		if err != nil {
			log.Debug().Err(err).Str("session", sessionID).Msg("live-web lookback read failed; falling back to classifier walk")
		} else if resolved {
			return prior
		}
	}
	return resolvePriorLiveWebTurn(leans, content, messages)
}
