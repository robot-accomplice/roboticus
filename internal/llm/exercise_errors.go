package llm

import (
	"encoding/json"
	"regexp"
	"strings"
)

var providerMessagePattern = regexp.MustCompile(`"message"\s*:\s*"((?:[^"\\]|\\.)*)"`)

// CompactProviderError turns provider/framework error chains into concise
// operator-facing text. The raw error remains available in logs/traces; human
// benchmark progress should not render JSON envelopes or wrapper chains.
func CompactProviderError(raw string) string {
	msg := strings.TrimSpace(raw)
	if msg == "" {
		return ""
	}
	prefixes := []string{
		"llm error: inference failed: ",
		"llm error: thinking failed: ",
		"llm error: reflection failed: ",
		"llm error: all providers failed: ",
		"llm error: ",
	}
	for {
		changed := false
		for _, prefix := range prefixes {
			if strings.HasPrefix(msg, prefix) {
				msg = strings.TrimSpace(strings.TrimPrefix(msg, prefix))
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	lower := strings.ToLower(msg)
	if idx := strings.Index(lower, "provider "); idx >= 0 {
		msg = strings.TrimSpace(msg[idx:])
	}
	if extracted := extractProviderJSONMessage(msg); extracted != "" {
		return extracted
	}
	return msg
}

func extractProviderJSONMessage(msg string) string {
	match := providerMessagePattern.FindStringSubmatch(msg)
	if len(match) != 2 {
		return ""
	}
	var decoded string
	if err := json.Unmarshal([]byte(`"`+match[1]+`"`), &decoded); err != nil {
		decoded = match[1]
	}
	decoded = strings.TrimSpace(decoded)
	if decoded == "" {
		return ""
	}
	lower := strings.ToLower(msg)
	if idx := strings.Index(lower, "provider "); idx >= 0 {
		providerPart := strings.TrimSpace(msg[idx:])
		if colon := strings.Index(providerPart, ":"); colon > 0 {
			return strings.TrimSpace(providerPart[:colon+1] + " " + decoded)
		}
	}
	return decoded
}

// ExerciseOutcomeIndicatesModelUnreachable is true for failures that say the
// selected local provider/model cannot currently run. Quality failures,
// contract failures, and cloud quota failures are intentionally excluded.
func ExerciseOutcomeIndicatesModelUnreachable(class ExerciseOutcomeClass) bool {
	switch class {
	case ExerciseOutcomeProviderUnreachable,
		ExerciseOutcomeModelUnavailable,
		ExerciseOutcomeRunnerFailure:
		return true
	default:
		return false
	}
}
