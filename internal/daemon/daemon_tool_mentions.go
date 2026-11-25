package daemon

import (
	"strings"
	"unicode"
)

func explicitlyRequestedRegisteredTools(query string, registered []string) []string {
	normalizedQuery := normalizeToolMentionText(query)
	if normalizedQuery == "" || len(registered) == 0 || !containsToolRequestVerb(normalizedQuery) {
		return nil
	}
	queryWords := strings.Fields(normalizedQuery)
	out := make([]string, 0, len(registered))
	for _, name := range registered {
		needle := normalizeToolMentionText(name)
		if needle == "" {
			continue
		}
		if explicitToolMention(normalizedQuery, queryWords, needle) {
			out = append(out, name)
		}
	}
	return out
}

func explicitToolMention(normalizedQuery string, queryWords []string, normalizedToolName string) bool {
	for _, verb := range []string{"use", "using", "call", "invoke", "run"} {
		if containsNormalizedPhrase(normalizedQuery, verb+" "+normalizedToolName) ||
			containsNormalizedPhrase(normalizedQuery, verb+" the "+normalizedToolName) ||
			containsNormalizedPhrase(normalizedQuery, verb+" "+normalizedToolName+" tool") ||
			containsNormalizedPhrase(normalizedQuery, verb+" the "+normalizedToolName+" tool") {
			return true
		}
	}
	if !containsToolNounNearName(queryWords, strings.Fields(normalizedToolName), 4) {
		return false
	}
	for _, verb := range []string{"reattempt", "retry", "try", "use", "using", "call", "invoke", "run"} {
		if containsNormalizedPhrase(normalizedQuery, verb) {
			return true
		}
	}
	return false
}

func containsToolRequestVerb(normalizedQuery string) bool {
	for _, verb := range []string{"use", "using", "call", "invoke", "run", "reattempt", "retry", "try"} {
		if containsNormalizedPhrase(normalizedQuery, verb) {
			return true
		}
	}
	return false
}

func containsToolNounNearName(queryWords, nameWords []string, maxDistance int) bool {
	if len(queryWords) == 0 || len(nameWords) == 0 {
		return false
	}
	for i := 0; i <= len(queryWords)-len(nameWords); i++ {
		matched := true
		for j, word := range nameWords {
			if queryWords[i+j] != word {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		for k, word := range queryWords {
			if word != "tool" {
				continue
			}
			if absInt(k-i) <= maxDistance || absInt(k-(i+len(nameWords)-1)) <= maxDistance {
				return true
			}
		}
	}
	return false
}

func normalizeToolMentionText(text string) string {
	text = strings.ToLower(strings.TrimSpace(text))
	var b strings.Builder
	b.Grow(len(text))
	lastSpace := true
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
			continue
		}
		if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func containsNormalizedPhrase(haystack, needle string) bool {
	needle = strings.TrimSpace(needle)
	if haystack == "" || needle == "" {
		return false
	}
	return strings.Contains(" "+haystack+" ", " "+needle+" ")
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
