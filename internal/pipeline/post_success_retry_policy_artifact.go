// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package pipeline

import (
	"fmt"
	agenttools "roboticus/internal/agent/tools"
	"strings"
)

func recoveredOutcomeForTerminalInferenceError(ctx *GuardContext) (string, bool) {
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

func artifactWriteOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if !artifactProofGapRetryReason(result.RetryReason) {
		return "", false
	}
	proof := latestSuccessfulArtifactWriteProof(ctx.ToolResults)
	if proof == nil {
		return "", false
	}
	path := strings.TrimSpace(proof.Path)
	if path == "" {
		path = strings.TrimSpace(proof.ResolvedPath)
	}
	if path == "" {
		return "Artifact write completed and was verified by typed write proof.", true
	}
	return "Wrote and verified `" + path + "`.", true
}

func latestSuccessfulArtifactWriteProof(results []ToolResultEntry) *agenttools.ArtifactProof {
	for i := len(results) - 1; i >= 0; i-- {
		tr := results[i]
		if !agenttools.WritesPersistentArtifact(tr.ToolName) || toolResultSignalsFailure(tr) {
			continue
		}
		if tr.ArtifactProof != nil {
			return tr.ArtifactProof
		}
		if proof, ok := agenttools.ParseArtifactProof(tr.Metadata); ok {
			return proof
		}
	}
	return nil
}

func schedulerCreateOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	return schedulerCreateOutcomeFromEvidence(ctx)
}

func schedulerCreateOutcomeFromEvidence(ctx *GuardContext) (string, bool) {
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

func latestSuccessfulCronCreateEvidence(results []ToolResultEntry) (cronCreateEvidence, bool) {
	for i := len(results) - 1; i >= 0; i-- {
		tr := results[i]
		if !strings.EqualFold(strings.TrimSpace(tr.ToolName), "cron") || toolResultSignalsFailure(tr) {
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

func projectReplyOnlyLiteralResult(content string, ctx *GuardContext) (string, bool) {
	if ctx == nil {
		return "", false
	}
	literal := replyOnlyLiteralCased(ctx.UserPrompt)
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

func replyOnlyLiteralCased(prompt string) string {
	if promptDirectiveIsUntrusted(prompt, replyOnlyLiteralRe) {
		return ""
	}
	matches := replyOnlyLiteralRe.FindStringSubmatch(prompt)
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

func projectInspectionListingResultFromToolEvidence(content string, ctx *GuardContext) (string, bool) {
	if ctx == nil || !inspectionListingCoverageRequired(ctx.UserPrompt) {
		return "", false
	}
	entries := inspectionEvidenceEntries(ctx.ToolResults)
	if len(entries) == 0 || contentMentionsObservedInspectionEntry(content, entries) {
		return "", false
	}
	return formatInspectionListingOutcome(entries, ctx), true
}
