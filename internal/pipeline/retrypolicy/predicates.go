package retrypolicy

import (
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/pipeline/artifacts"
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/turntext"
	"regexp"
	"strings"
)

// Lifted verbatim from guards_truthfulness.go (deleted with the guards/verifier).
var webEvidenceURLRE = regexp.MustCompile(`https?://[^\s<>"')]+`)

// Lifted verbatim from guards_behavioral_deferral_evidence.go (deleted with the guards/verifier).
func RequestedActionClass(ctx *guards.GuardContext) agenttools.OperationClass {
	classes := RequestedActionClasses(ctx)
	if len(classes) > 0 {
		return classes[0]
	}
	return agenttools.OperationUnknown
}

// Lifted verbatim from guards_behavioral_deferral_evidence.go (deleted with the guards/verifier).
func RequestedActionClasses(ctx *guards.GuardContext) []agenttools.OperationClass {
	if ctx == nil {
		return nil
	}
	var classes []agenttools.OperationClass
	seen := map[agenttools.OperationClass]struct{}{}
	for _, item := range ctx.RequiredActionEvidence {
		class := agenttools.OperationClass(strings.TrimSpace(item))
		if class == "" || class == agenttools.OperationUnknown {
			continue
		}
		if _, ok := seen[class]; ok {
			continue
		}
		seen[class] = struct{}{}
		classes = append(classes, class)
	}
	if len(classes) > 0 {
		return classes
	}
	switch {
	case artifacts.LooksLikeArtifactWriteTurn(ctx.UserPrompt):
		return []agenttools.OperationClass{agenttools.OperationArtifactWrite}
	case turntext.LooksLikePublicWebReadTurn(ctx.UserPrompt, ctx.TurnLeansLiveWeb):
		return []agenttools.OperationClass{agenttools.OperationWebRead}
	case turntext.LooksLikeFocusedInspectionTurn(ctx.UserPrompt, ctx.TurnLeansInspection) && inspectionPromptHasResolvableTarget(ctx.UserPrompt):
		return []agenttools.OperationClass{agenttools.OperationWorkspaceInspect}
	default:
		return nil
	}
}

// Lifted verbatim from guards_behavioral_deferral.go (deleted with the guards/verifier).
func responseIsPureTaskDeferral(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	deferralStarts := []string{
		"i'll investigate", "i will investigate", "let me investigate",
		"i'll examine", "i will examine", "let me examine",
		"i'll check", "i will check", "let me check",
		"i'll inspect", "i will inspect", "let me inspect",
		"i'll pull", "i will pull", "let me pull",
		"i need to check", "i need to inspect", "i need to examine",
	}
	matched := false
	for _, prefix := range deferralStarts {
		if strings.HasPrefix(lower, prefix) {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}
	return !turntext.ContainsAnyMarker(lower, []string{
		"found ", "observed ", "result:", "results:", "because ", "therefore ",
		"these are ", "the evidence ",
	})
}

// Lifted verbatim from guards_behavioral_deferral.go (deleted with the guards/verifier).
var inlineCodeIdentifierRe = regexp.MustCompile("`([^`]{2,120})`")

// Lifted verbatim from guards_truthfulness_webread.go (deleted with the guards/verifier).
func currentInfoWebReadValueGroundingRequired(ctx *guards.GuardContext) bool {
	if ctx == nil || RequestedActionClass(ctx) != agenttools.OperationWebRead {
		return false
	}
	if ctx.HasIntent("current_events") {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(ctx.UserPrompt + "\n" + ctx.OriginalUserPrompt))
	if lower == "" {
		return false
	}
	liveMarkers := []string{
		"right now", "today", "latest", "live",
		"weather", "forecast", "temperature", "rain", "snow", "storm", "thunderstorm",
		"flight", "airport", "departures", "arrivals", "delay", "delays", "cancellations", "disruptions",
		"route", "trip", "traffic", "road conditions", "price", "score", "news", "status",
	}
	return turntext.ContainsAnyMarker(lower, liveMarkers)
}

// Lifted verbatim from guards_truthfulness_capability.go (deleted with the guards/verifier).
func inspectionPromptHasResolvableTarget(prompt string) bool {
	if len(turntext.ExtractInspectionPathCandidates(prompt)) > 0 {
		return true
	}
	lower := strings.ToLower(prompt)
	return turntext.ContainsAnyMarker(lower, []string{
		"current working directory",
		"current directory",
		"current repository",
		"current repo",
		"workspace",
		"code folder",
		"code directory",
		"desktop vault",
		"workspace vault",
		"home folder",
		"home directory",
		"my home",
		"downloads folder",
		"download folder",
		"my downloads",
		"desktop folder",
		"documents folder",
	})
}
