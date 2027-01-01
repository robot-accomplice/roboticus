package pipeline

import (
	"roboticus/internal/pipeline/turntext"
	"strings"
)

const priorLiveInfoPolicyNote = "\n\n[Prior live-info request context for turn policy only]\n"

// EffectiveTurnPolicyContent preserves the control-plane obligation for short
// corrections. It is deliberately used only for policy/perception; the model
// still receives the user's actual turn text.
//
// The inherited prior turn is resolved once at decomposition and stored on the
// session. The inheritance gate is NOT repeated here: the session value is only
// ever set when the gate passed, so a non-empty value is already authorized.
func EffectiveTurnPolicyContent(content string, sess *Session) string {
	if sess == nil {
		return content
	}
	if prior := sess.PriorLiveWebTurn(); prior != "" {
		return content + priorLiveInfoPolicyNote + prior
	}
	return content
}

// LooksLikeFreshExternalInfoContinuation identifies short operator turns that
// request source/evidence output for an earlier live-information task. The
// earlier task supplies the actual obligation; this helper only says the
// current wording is a continuation candidate.
func LooksLikeFreshExternalInfoContinuation(content string) bool {
	// An explicit subject change breaks the continuation: a turn that announces a
	// new topic must NOT inherit the prior live-info (web-read) routing, even when
	// it opens with a correction-shaped cue like "Actually,". Without this, a turn
	// such as "Actually, let's move on to another subject: <cron question>" was read
	// as continuing the earlier web-research topic and inherited its web-read tool
	// surface, dropping the correct (e.g. scheduling/cron) tools for the new topic.
	if signalsTopicChange(content) {
		return false
	}
	return turntext.LooksLikeCorrectionTurn(content) || turntext.LooksLikeSourceDatasetContinuation(content)
}

// signalsTopicChange reports whether the turn explicitly announces a switch to a
// new subject. Such a turn starts a fresh obligation and must not inherit the
// prior turn's live-info/web-read routing context.
func signalsTopicChange(content string) bool {
	lower := strings.ToLower(content)
	for _, marker := range []string{
		"move on to another", "move on to a different", "moving on to",
		"another subject", "different subject", "change of subject",
		"change the subject", "changing the subject", "new subject",
		"new topic", "different topic", "switch topics", "switching topics",
		"let's switch to", "on a different note", "on another note",
		"unrelated", "off topic", "off-topic", "different question",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
