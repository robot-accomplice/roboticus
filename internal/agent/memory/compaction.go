package memory

import (
	"strings"
	"unicode/utf8"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// CompactText trims rendered memory text to fit within maxTokens while keeping
// section headers intact.
func CompactText(text string, maxTokens int) string {
	if text == "" || maxTokens <= 0 {
		return ""
	}

	if llm.EstimateTokens(text) <= maxTokens {
		return text
	}

	var out strings.Builder
	used := 0

	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}

		// Section headers pass through unchanged.
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			headerTokens := llm.EstimateTokens(line)
			if used+headerTokens > maxTokens {
				break
			}
			if out.Len() > 0 {
				out.WriteByte('\n')
			}
			out.WriteString(line)
			out.WriteByte('\n')
			used += headerTokens
			continue
		}

		compressed := compressEntry(line, core.DefaultMemoryToolSummaryMaxChars)
		lineTokens := llm.EstimateTokens(compressed)
		if used+lineTokens > maxTokens {
			break
		}
		out.WriteString(compressed)
		out.WriteByte('\n')
		used += lineTokens
	}

	return strings.TrimRight(out.String(), "\n ")
}

func compressEntry(content string, maxChars int) string {
	text := strings.TrimSpace(content)

	text = strings.ReplaceAll(text, "**", "")
	text = strings.ReplaceAll(text, "## ", "")
	text = strings.ReplaceAll(text, "### ", "")

	if strings.Contains(text, "\n") {
		lines := strings.Split(text, "\n")
		cleaned := lines[:0]
		for _, l := range lines {
			l = strings.TrimSpace(l)
			if l != "" {
				cleaned = append(cleaned, l)
			}
		}
		text = strings.Join(cleaned, "; ")
	}

	text = strings.TrimPrefix(text, "- ")
	text = strings.TrimPrefix(text, "• ")

	for {
		start := strings.Index(text, "[")
		if start < 0 {
			break
		}
		end := strings.Index(text[start:], "]")
		if end < 0 {
			break
		}
		inner := text[start+1 : start+end]
		if strings.Contains(inner, "|") ||
			strings.Contains(inner, "sim=") ||
			strings.Contains(inner, "_memory") {
			left := strings.TrimRight(text[:start], " ")
			right := strings.TrimLeft(text[start+end+1:], " ")
			text = left + right
			continue
		}
		break
	}

	if utf8.RuneCountInString(text) > maxChars {
		runes := []rune(text)
		truncated := runes[:maxChars]
		text = string(truncated)

		if lastSpace := strings.LastIndex(text, " "); lastSpace > maxChars/2 {
			text = text[:lastSpace]
		}
		text += "..."
	}

	return text
}
