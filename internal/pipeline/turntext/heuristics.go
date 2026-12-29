package turntext

import "strings"

func IsClearlyNegativeContinuation(lower string) bool {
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
