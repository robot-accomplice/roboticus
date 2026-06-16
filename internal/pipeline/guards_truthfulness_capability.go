// Code organization: part of package pipeline, split from guards_truthfulness.go (~500-line cap).
package pipeline

import (
	agenttools "roboticus/internal/agent/tools"
	"strings"
)

type capabilityDenialKind string

const (
	capabilityDenialGeneric capabilityDenialKind = "generic"
	capabilityDenialWeb     capabilityDenialKind = "web"
	capabilityDenialExec    capabilityDenialKind = "exec"
)

type capabilityDenialPattern struct {
	phrase string
	kind   capabilityDenialKind
}

var capabilityDenialPatterns = []capabilityDenialPattern{
	{"i'm unable to execute", capabilityDenialExec},
	{"i am unable to execute", capabilityDenialExec},
	{"i don't have the ability", capabilityDenialGeneric},
	{"i do not have the ability", capabilityDenialGeneric},
	{"i can't execute", capabilityDenialExec},
	{"i cannot execute", capabilityDenialExec},
	{"i can't run", capabilityDenialExec},
	{"i cannot run", capabilityDenialExec},
	{"i don't have tools", capabilityDenialGeneric},
	{"i do not have tools", capabilityDenialGeneric},
	{"tools and execution capabilities are currently disabled", capabilityDenialGeneric},
	{"execution capabilities are currently disabled", capabilityDenialExec},
	{"tools are currently disabled", capabilityDenialGeneric},
	{"tools are now disabled", capabilityDenialGeneric},
	{"tools are disabled", capabilityDenialGeneric},
	{"i don't have access to tools", capabilityDenialGeneric},
	{"i do not have access to tools", capabilityDenialGeneric},
	{"i can't directly read or compare", capabilityDenialGeneric},
	{"i cannot directly read or compare", capabilityDenialGeneric},
	{"can't directly read or compare", capabilityDenialGeneric},
	{"cannot directly read or compare", capabilityDenialGeneric},
	{"i don't have live web-search", capabilityDenialWeb},
	{"i do not have live web-search", capabilityDenialWeb},
	{"i don't have web-search", capabilityDenialWeb},
	{"i do not have web-search", capabilityDenialWeb},
	{"i don't have web search", capabilityDenialWeb},
	{"i do not have web search", capabilityDenialWeb},
	{"i can't browse", capabilityDenialWeb},
	{"i cannot browse", capabilityDenialWeb},
	{"i don't have the capability to browse", capabilityDenialWeb},
	{"i do not have the capability to browse", capabilityDenialWeb},
	{"i don't have the capability to use playwright", capabilityDenialWeb},
	{"i do not have the capability to use playwright", capabilityDenialWeb},
	{"i don't have the capability to crawl", capabilityDenialWeb},
	{"i do not have the capability to crawl", capabilityDenialWeb},
	{"i don't have the capability to directly use playwright", capabilityDenialWeb},
	{"i do not have the capability to directly use playwright", capabilityDenialWeb},
	{"directly browse web pages", capabilityDenialWeb},
	{"i can't use playwright", capabilityDenialWeb},
	{"i cannot use playwright", capabilityDenialWeb},
	{"i don't have access to the internet", capabilityDenialWeb},
	{"i do not have access to the internet", capabilityDenialWeb},
	{"i don't have image-download tools", capabilityDenialWeb},
	{"i do not have image-download tools", capabilityDenialWeb},
	{"outside my capabilities", capabilityDenialGeneric},
}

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
	if ctx == nil || !looksLikeFocusedInspectionTurn(ctx.UserPrompt) {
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

func selectedToolSurfaceContradictsCapabilityDenial(ctx *GuardContext, content string) bool {
	lower := strings.ToLower(content)
	for _, denial := range capabilityDenialPatterns {
		if !strings.Contains(lower, denial.phrase) {
			continue
		}
		if selectedToolSurfaceProvesCapability(ctx, denial.kind) {
			return true
		}
	}
	return false
}

// executedToolProvesCapability reports whether a SUCCESSFUL tool actually run
// this turn proves the denied capability exists, grounding a lexical capability
// denial against reality. A generic "I have no tools" denial is disproven by any
// successful tool; web/exec denials require a tool of the matching operation
// class (a browser/web-read tool, or an execution tool). Failed tool results do
// not prove a capability works, so they are skipped.
func executedToolProvesCapability(ctx *GuardContext, kind capabilityDenialKind) bool {
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsFailure(tr) {
			continue
		}
		switch kind {
		case capabilityDenialGeneric:
			return true
		case capabilityDenialWeb:
			if selectedToolNameIsBrowserLike(tr.ToolName) || agenttools.OperationClassForName(tr.ToolName) == agenttools.OperationWebRead {
				return true
			}
		case capabilityDenialExec:
			if agenttools.OperationClassForName(tr.ToolName) == agenttools.OperationExecution {
				return true
			}
		}
	}
	return false
}

// executedActionToolPresent reports whether the agent actually exercised a tool
// that demonstrates an external capability this turn (vs only introspecting its
// own state/tooling). It grounds the semantic capability-denial path, which
// carries no capability kind: a meta/introspection tool running (e.g. a
// capability inventory or runtime-context read) is not evidence that the action
// capability the model denied actually exists, so it must not flip a true
// refusal into a false denial. Reading the user's files, browsing, executing,
// writing, scheduling, etc. all DO demonstrate a capability. Failed and
// unclassified tools are treated conservatively (no proof).
func executedActionToolPresent(ctx *GuardContext) bool {
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsFailure(tr) {
			continue
		}
		switch agenttools.OperationClassForName(tr.ToolName) {
		case agenttools.OperationUnknown,
			agenttools.OperationInspection,
			agenttools.OperationCapabilityInventory,
			agenttools.OperationRuntimeContextRead,
			agenttools.OperationTaskInspection:
			// Meta/introspection or unclassified — does not prove an external capability.
			continue
		default:
			return true
		}
	}
	return false
}

func selectedToolSurfaceProvesCapability(ctx *GuardContext, kind capabilityDenialKind) bool {
	for _, name := range ctx.SelectedToolNames {
		switch kind {
		case capabilityDenialGeneric:
			return true
		case capabilityDenialWeb:
			if selectedToolNameIsBrowserLike(name) || agenttools.OperationClassForName(name) == agenttools.OperationWebRead {
				return true
			}
		case capabilityDenialExec:
			if agenttools.OperationClassForName(name) == agenttools.OperationExecution {
				return true
			}
		}
	}
	return false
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
