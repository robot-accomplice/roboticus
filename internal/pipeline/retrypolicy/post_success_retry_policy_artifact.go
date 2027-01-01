// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package retrypolicy

import (
	"roboticus/internal/pipeline/turntext"
	"strings"
)

func ReplyOnlyLiteralCased(prompt string) string {
	if turntext.PromptDirectiveIsUntrusted(prompt, turntext.ReplyOnlyLiteralRe) {
		return ""
	}
	matches := turntext.ReplyOnlyLiteralRe.FindStringSubmatch(prompt)
	if len(matches) < 2 {
		return ""
	}
	literal := strings.TrimSpace(matches[1])
	switch strings.ToLower(literal) {
	case "the", "number", "count", "digit", "digits":
		return ""
	default:
		return literal
	}
}
