// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package retrypolicy

import (
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/turntext"
	"strings"
)

func ProjectReplyOnlyLiteralResult(content string, ctx *guards.GuardContext) (string, bool) {
	if ctx == nil {
		return "", false
	}
	literal := ReplyOnlyLiteralCased(ctx.UserPrompt)
	if literal == "" {
		return "", false
	}
	// A reply-only-literal contract must ship EXACTLY the literal. Only an already-exact
	// answer needs no projection; any recognizable drift (trailing punctuation like
	// "READY.", case like "ready", surrounding whitespace, or extra prose) is projected
	// to the exact literal so downstream exact-match consumers see the bare token.
	if strings.TrimSpace(content) == literal {
		return "", false
	}
	return literal, true
}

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
