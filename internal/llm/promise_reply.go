package llm

import (
	"regexp"
	"strings"
)

var (
	emptyCodeFencePattern      = regexp.MustCompile("(?s)```[a-zA-Z0-9_-]*\\s*```")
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
)

// StripEmptyCodeFences removes empty fenced code blocks (such as "```json\n```"
// or trailing stray "```") so fence-only replies are recognized as empty (#265).
func StripEmptyCodeFences(text string) string {
	cleaned := emptyCodeFencePattern.ReplaceAllString(text, "")
	cleaned = strings.TrimSpace(cleaned)
	if strings.Count(cleaned, "```")%2 == 1 {
		cleaned = strings.TrimSuffix(cleaned, "```")
	}
	return strings.TrimSpace(cleaned)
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
		"cannot ", "can't ", "unable to", "could not", "blocked", "failed", "not available",
		"no tool", "permission denied", "denied", "only file", "contains ", "found ", "summariz",
	}
	for _, marker := range completionOrBlocker {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	return promiseActionPattern.MatchString(cleaned)
}
