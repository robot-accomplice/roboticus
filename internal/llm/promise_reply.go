package llm

import (
	"regexp"
	"strings"
)

var (
	bracketedModelTokenPattern = regexp.MustCompile(`\[[A-Z0-9]{16,}\]`)

	// promiseActionPattern matches short future-tense or self-directed
	// announcements ("I'll create...", "I'm going to check...", "let me pull up...",
	// "let me first locate...") while intentionally excluding "let me know".
	promiseActionPattern = regexp.MustCompile(
		`(?i)\b(?:` +
			`(?:i(?:'ll| will|(?:'m| am) going to))\s+(?:(?:now|first|immediately|quickly)\s+)*` +
			`(?:(?:start|begin)\s+by\s+\w+ing|(?:create|write|pull|fetch|grab|check|inspect|look|locate|retrieve|find|search|query|read|produce|generate|refactor|help|open|examine|verify|review|run|list|gather))` +
			`|` +
			`let me\s+(?:(?:first|immediately|quickly|now|just)\s+)*` +
			`(?:pull|fetch|grab|check|inspect|look|locate|retrieve|find|search|query|read|create|write|start|begin|see|open|examine|verify|review|run|list|gather)` +
			`)\b`,
	)
	// conditionalOfferPattern strips user-dependent offers ("let me know and I will
	// search again") so an honest "not found" reply that offers follow-up help is
	// not misclassified as a promise-only reply.
	conditionalOfferPattern = regexp.MustCompile(`(?i)\blet me know\b[^.!?\n]*\band\s+i(?:'ll| will)\b[^.!?\n]*`)
)

// StripEmptyCodeFences removes empty fenced code blocks (such as "```json\n```"
// or trailing stray "```") so fence-only replies are recognized as empty (#265).
// It walks opening/closing fence pairs in order so two adjacent non-empty code
// blocks are never merged across their closing/opening boundary (#322).
func StripEmptyCodeFences(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	pos := 0
	for pos < len(text) {
		openRel := strings.Index(text[pos:], "```")
		if openRel < 0 {
			b.WriteString(text[pos:])
			break
		}
		openIdx := pos + openRel
		b.WriteString(text[pos:openIdx])

		afterOpen := openIdx + 3
		closeRel := strings.Index(text[afterOpen:], "```")
		if closeRel < 0 {
			b.WriteString(text[openIdx:])
			break
		}
		closeIdx := afterOpen + closeRel
		inner := text[afterOpen:closeIdx]
		if !isEmptyFenceBody(inner) {
			b.WriteString(text[openIdx : closeIdx+3])
		}
		pos = closeIdx + 3
	}

	cleaned := strings.TrimSpace(b.String())
	if strings.Count(cleaned, "```")%2 == 1 {
		cleaned = strings.TrimSuffix(cleaned, "```")
	}
	return strings.TrimSpace(cleaned)
}

func isEmptyFenceBody(inner string) bool {
	i := 0
	for i < len(inner) {
		c := inner[i]
		isLangChar := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
		if !isLangChar {
			break
		}
		i++
	}
	return strings.TrimSpace(inner[i:]) == ""
}

// IsPromiseOnlyReply reports whether text only announces future work ("I'll create...",
// "Let me pull up...", "I'll start by...") without reporting completed work or
// explaining a blocker (#265, #282).
func IsPromiseOnlyReply(text string) bool {
	cleaned := bracketedModelTokenPattern.ReplaceAllString(StripEmptyCodeFences(text), "")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" || len(cleaned) > 420 {
		return false
	}
	lower := strings.ToLower(cleaned)
	completionOrBlocker := []string{
		"created ", "wrote ", "written ", "updated ", "saved ", "completed", "finished",
		"cannot ", "can't ", "unable to", "could not", "couldn't", "didn't find", "did not find",
		"no results", "no information", "i searched", "blocked", "failed", "not available",
		"no tool", "permission denied", "denied", "only file", "contains ", "found ", "summariz",
	}
	for _, marker := range completionOrBlocker {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	candidate := conditionalOfferPattern.ReplaceAllString(cleaned, "")
	return promiseActionPattern.MatchString(candidate)
}
