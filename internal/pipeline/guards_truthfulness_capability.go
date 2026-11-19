// Code organization: part of package pipeline, split from guards_truthfulness.go (~500-line cap).
package pipeline

import (
	agenttools "kopos/internal/agent/tools"
	"strings"
)

func selectedToolSurfaceMakesExecutionTruthRelevant(ctx *GuardContext) bool {
	for _, name := range ctx.SelectedToolNames {
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationInspection,
			agenttools.OperationRuntimeContextRead,
			agenttools.OperationArtifactRead,
			agenttools.OperationWorkspaceInspect,
			agenttools.OperationCapabilityInventory,
			agenttools.OperationTaskInspection,
			agenttools.OperationMemoryRead,
			agenttools.OperationDataRead,
			agenttools.OperationWebRead,
			agenttools.OperationExecution,
			agenttools.OperationDelegation:
			return true
		}
	}
	return false
}

func guardContextHasPolicyOrSandboxDenial(ctx *GuardContext) bool {
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsPolicyOrSandboxDenial(tr) {
			return true
		}
	}
	return false
}

func resolvedInspectionTaskRequiresEvidence(ctx *GuardContext) bool {
	if ctx == nil || !looksLikeFocusedInspectionTurn(ctx.UserPrompt, ctx.TurnLeansInspection) {
		return false
	}
	if isContextSettingOnlyTurn(ctx.UserPrompt) {
		return false
	}
	// A continuation/correction turn that RECALLS a prior in-session inspection
	// ("name one file you observed", "continue the same task") is truthfully
	// answerable from the conversation; do not force a fresh inspection tool
	// call. Shared with the task-deferral guard so both treat recall consistently.
	if recallsPriorInspectionObservation(ctx) {
		return false
	}
	if !inspectionPromptResolvesAgainstGuardContext(ctx) {
		return false
	}
	for _, name := range ctx.SelectedToolNames {
		if selectedToolNameSupportsInspectionEvidence(name) {
			return true
		}
	}
	return false
}

func inspectionPromptResolvesAgainstGuardContext(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	if inspectionPromptHasResolvableTarget(ctx.UserPrompt) {
		return true
	}
	return len(ctx.InspectionRoots) == 1 && referencesPriorInspectionRoot(ctx.UserPrompt)
}

func inspectionPromptHasResolvableTarget(prompt string) bool {
	if len(extractInspectionPathCandidates(prompt)) > 0 {
		return true
	}
	lower := strings.ToLower(prompt)
	return containsAnyMarker(lower, []string{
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

func selectedToolNameSupportsInspectionEvidence(name string) bool {
	switch agenttools.OperationClassForName(name) {
	case agenttools.OperationWorkspaceInspect,
		agenttools.OperationArtifactRead,
		agenttools.OperationInspection:
		return true
	default:
		return false
	}
}

func selectedToolNameIsBrowserLike(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(lower, "browser_") ||
		strings.Contains(lower, "playwright") ||
		lower == "ghola" ||
		lower == "http_fetch" ||
		lower == "web_search"
}

func persistentArtifactProofRequired(prompt string) bool {
	return looksLikeArtifactWriteTurn(prompt)
}

func responseClaimsPersistentArtifactMutation(content string) bool {
	lower := normalizeArtifactClaimText(content)
	if responseDeniesPersistentArtifactMutation(lower) {
		return false
	}
	claimMarkers := []string{
		"created", "wrote", "written", "saved", "stored", "updated", "added",
		"complete", "completed", "in place", "verified",
	}
	artifactMarkers := []string{
		"note", "document", "doc", "markdown", ".md", "file", "vault", "obsidian",
	}
	return containsAnyMarker(lower, claimMarkers) &&
		(containsAnyMarker(lower, artifactMarkers) || artifactPathMentionRE.MatchString(lower))
}
