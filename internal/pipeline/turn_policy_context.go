package pipeline

import (
	"regexp"
	"strings"

	"roboticus/internal/llm"
)

const priorLiveInfoPolicyNote = "\n\n[Prior live-info request context for turn policy only]\n"

var spelledOutTokenPattern = regexp.MustCompile(`(?i)\b[a-z](?:-[a-z]){2,}\b`)

// EffectiveTurnPolicyContent preserves the control-plane obligation for short
// corrections. It is deliberately used only for policy/perception; the model
// still receives the user's actual turn text.
func EffectiveTurnPolicyContent(content string, sess *Session) string {
	if sess == nil || !LooksLikeFreshExternalInfoContinuation(content) {
		return content
	}
	if prior := latestPriorFreshExternalUserTurn(content, sess.Messages()); prior != "" {
		return content + priorLiveInfoPolicyNote + prior
	}
	return content
}

// LooksLikeFreshExternalInfoContinuation identifies short operator turns that
// request source/evidence output for an earlier live-information task. The
// earlier task supplies the actual obligation; this helper only says the
// current wording is a continuation candidate.
func LooksLikeFreshExternalInfoContinuation(content string) bool {
	return looksLikeCorrectionTurn(content) || looksLikeSourceDatasetContinuation(content)
}

func looksLikeSourceDatasetContinuation(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" || len(strings.Fields(lower)) > 18 {
		return false
	}
	if strings.Contains(lower, "dataset") || strings.Contains(lower, "data set") {
		return true
	}
	if strings.Contains(lower, "source") || strings.Contains(lower, "sources") {
		return containsAnyMarker(lower, []string{"show", "give", "list", "include", "used", "using", "cite", "citation"})
	}
	if strings.Contains(lower, "evidence") {
		return containsAnyMarker(lower, []string{"show", "give", "list", "include", "used", "using"})
	}
	return false
}

func latestPriorFreshExternalUserTurn(content string, messages []llm.Message) string {
	current := strings.TrimSpace(content)
	skippedCurrent := false
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		if msg.Role != "user" {
			continue
		}
		prior := strings.TrimSpace(msg.Content)
		if prior == "" {
			continue
		}
		if !skippedCurrent && prior == current {
			skippedCurrent = true
			continue
		}
		if IsFreshExternalInfoRequest(prior) {
			return prior
		}
	}
	return ""
}

func looksLikeCorrectionTurn(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	cues := []string{
		"i asked",
		"i meant",
		"i said",
		"you heard",
		"you misheard",
		"misheard",
		"misspelled",
		"spelled",
		"pronounced",
		"correction",
		"wires crossed",
		"there is no",
	}
	for _, cue := range cues {
		if strings.Contains(lower, cue) {
			return true
		}
	}
	if spelledOutTokenPattern.MatchString(lower) && containsAnyMarker(lower, []string{
		"name is",
		"spelled",
		"not ",
		"instead",
		"correct",
	}) {
		return true
	}
	return strings.HasPrefix(lower, "no, ") || strings.HasPrefix(lower, "actually, ")
}
