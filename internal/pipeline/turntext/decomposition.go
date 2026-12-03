package turntext

import (
	"strings"
	"unicode"
)

// ExtractSubtasks identifies numbered or bulleted items in the content.
func ExtractSubtasks(content string) []string {
	lines := strings.Split(content, "\n")
	var tasks []string

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		// Numbered list: "1. ...", "2) ...", etc.
		if len(trimmed) >= 3 && unicode.IsDigit(rune(trimmed[0])) {
			rest := strings.TrimLeft(trimmed, "0123456789")
			if len(rest) > 0 && (rest[0] == '.' || rest[0] == ')') {
				task := strings.TrimSpace(rest[1:])
				if task != "" {
					tasks = append(tasks, task)
				}
				continue
			}
		}

		// Bulleted list: "- ...", "* ...", "• ..."
		if trimmed[0] == '-' || trimmed[0] == '*' {
			task := strings.TrimSpace(trimmed[1:])
			if task != "" {
				tasks = append(tasks, task)
			}
		}
	}
	return tasks
}
