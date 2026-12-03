// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package retrypolicy

import (
	"fmt"
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/turntext"
	"strings"
)

func RecoveredOutcomeForTerminalInferenceError(ctx *guards.GuardContext) (string, bool) {
	if ctx == nil {
		return "", false
	}
	if recovered, ok := webReadOutcomeFromEvidence(ctx); ok {
		return recovered, true
	}
	if recovered, ok := schedulerCreateOutcomeFromEvidence(ctx); ok {
		return recovered, true
	}
	return "", false
}

func schedulerCreateOutcomeFromEvidence(ctx *guards.GuardContext) (string, bool) {
	evidence, ok := latestSuccessfulCronCreateEvidence(ctx.ToolResults)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("Created cron job `%s` with schedule `%s` and task `%s`.", evidence.Name, evidence.Schedule, evidence.Task), true
}

type cronCreateEvidence struct {
	Name     string
	Schedule string
	Task     string
}

func latestSuccessfulCronCreateEvidence(results []guards.ToolResultEntry) (cronCreateEvidence, bool) {
	for i := len(results) - 1; i >= 0; i-- {
		tr := results[i]
		if !strings.EqualFold(strings.TrimSpace(tr.ToolName), "cron") || guards.ToolResultSignalsFailure(tr) {
			continue
		}
		evidence, ok := parseCronCreateEvidence(tr.Output)
		if ok {
			return evidence, true
		}
	}
	return cronCreateEvidence{}, false
}

func parseCronCreateEvidence(output string) (cronCreateEvidence, bool) {
	matches := cronCreateEvidenceRe.FindStringSubmatch(output)
	if len(matches) != 4 {
		return cronCreateEvidence{}, false
	}
	evidence := cronCreateEvidence{
		Name:     strings.TrimSpace(matches[1]),
		Schedule: strings.TrimSpace(matches[2]),
		Task:     strings.TrimSpace(matches[3]),
	}
	if evidence.Name == "" || evidence.Schedule == "" || evidence.Task == "" {
		return cronCreateEvidence{}, false
	}
	return evidence, true
}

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
