package turntext

import (
	"strings"

	"roboticus/internal/textutil"
)

// Lifted verbatim from guards_behavioral.go (deleted with the guards/verifier).
func ReturnToPriorTopicPrompt(prompt string) bool {
	lower := strings.ToLower(prompt)
	return ContainsAnyMarker(lower, []string{
		"return to",
		"back to",
		"narrowed topic",
		"what did we narrow",
		"restate the narrowed",
		"resume",
	})
}

// Lifted verbatim from guards_truthfulness.go (deleted with the guards/verifier).
// Truncate shortens a string to maxLen, appending "..." if truncated.
func Truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return textutil.TruncateBytes(s, maxLen) + "..."
}

// TruncateChars truncates a string to at most maxChars characters (runes, not bytes).
func TruncateChars(s string, maxChars int) string {
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	return string(runes[:maxChars])
}
