// Code organization: part of package pipeline, split from guards_behavioral.go (~500-line cap).
package pipeline

import (
	agenttools "kopos/internal/agent/tools"
	"regexp"
	"strings"
)

func requiresGenericToolDemonstrationEvidence(ctx *GuardContext) bool {
	return ctx != nil &&
		guardContextHasActionSurface(ctx) &&
		requiresActionSpecificEvidence(ctx) &&
		requestedActionClass(ctx) == agenttools.OperationUnknown
}

func hasStructuredRequiredActionEvidence(ctx *GuardContext) bool {
	return ctx != nil && len(ctx.RequiredActionEvidence) > 0
}

func hasEnforceableRequiredActionEvidence(ctx *GuardContext) bool {
	if ctx == nil || len(ctx.RequiredActionEvidence) == 0 {
		return false
	}
	for _, class := range requestedActionClasses(ctx) {
		for _, name := range ctx.SelectedToolNames {
			if toolResultMatchesRequestedAction(class, name) {
				return true
			}
		}
		for _, result := range ctx.ToolResults {
			if toolResultMatchesRequestedAction(class, result.ToolName) {
				return true
			}
		}
	}
	return false
}

func guardContextHasActionSurface(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	return len(ctx.SelectedToolNames) > 0 || len(ctx.ToolResults) > 0
}

func requestedActionClass(ctx *GuardContext) agenttools.OperationClass {
	classes := requestedActionClasses(ctx)
	if len(classes) > 0 {
		return classes[0]
	}
	return agenttools.OperationUnknown
}

func requestedActionClasses(ctx *GuardContext) []agenttools.OperationClass {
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
	lower := strings.ToLower(ctx.UserPrompt)
	switch {
	case looksLikeSchedulingTask(lower):
		return []agenttools.OperationClass{agenttools.OperationScheduling}
	case looksLikeArtifactWriteTurn(ctx.UserPrompt):
		return []agenttools.OperationClass{agenttools.OperationArtifactWrite}
	case looksLikePublicWebReadTurn(ctx.UserPrompt):
		return []agenttools.OperationClass{agenttools.OperationWebRead}
	case looksLikeFocusedInspectionTurn(ctx.UserPrompt, ctx.TurnLeansInspection) && inspectionPromptHasResolvableTarget(ctx.UserPrompt):
		return []agenttools.OperationClass{agenttools.OperationWorkspaceInspect}
	default:
		return nil
	}
}

func looksLikeArtifactWriteTurn(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	return len(ParseExpectedArtifactSpecs(content)) > 0 ||
		looksLikeArtifactWriteRetryTurn(content) ||
		looksLikeBoundedAuthoringTask(lower) ||
		looksLikeFilesystemAuthoringTurn(lower)
}

func genericToolDemonstrationIgnoresExecutedTool(ctx *GuardContext, content string) bool {
	executed := nonInventorySuccessfulToolNames(ctx)
	if len(executed) == 0 {
		return false
	}
	lower := strings.ToLower(content)
	for _, name := range executed {
		if contentMentionsExecutedTool(lower, name) {
			return false
		}
	}
	return true
}

func genericToolDemonstrationHasOpenEndedTail(ctx *GuardContext, content string) bool {
	if len(nonInventoryToolResultNames(ctx)) == 0 {
		return false
	}
	lower := strings.ToLower(content)
	return containsAnyMarker(lower, []string{
		"i will ",
		"i'll ",
		"if you need",
		"if you confirm",
		"let me know",
		"please confirm",
		"to proceed",
		"to finalize",
		"must now",
		"would you like",
		"what else",
		"anything else",
		"need further",
		"need specific actions",
		"another inquiry",
	})
}

func nonInventorySuccessfulToolNames(ctx *GuardContext) []string {
	if ctx == nil {
		return nil
	}
	out := make([]string, 0, len(ctx.ToolResults))
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsFailure(tr) {
			continue
		}
		op := agenttools.OperationClassForName(tr.ToolName)
		if isGenericIntrospectionOperation(op) {
			continue
		}
		out = append(out, strings.TrimSpace(tr.ToolName))
	}
	return out
}

func nonInventoryToolResultNames(ctx *GuardContext) []string {
	if ctx == nil {
		return nil
	}
	out := make([]string, 0, len(ctx.ToolResults))
	for _, tr := range ctx.ToolResults {
		op := agenttools.OperationClassForName(tr.ToolName)
		if isGenericIntrospectionOperation(op) {
			continue
		}
		out = append(out, strings.TrimSpace(tr.ToolName))
	}
	return out
}

func contentMentionsExecutedTool(lowerContent, toolName string) bool {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if name == "" {
		return false
	}
	if strings.Contains(lowerContent, name) ||
		strings.Contains(lowerContent, strings.ReplaceAll(name, "_", " ")) ||
		strings.Contains(lowerContent, strings.ReplaceAll(name, "-", " ")) {
		return true
	}
	switch name {
	case "inventory_projects":
		return containsAnyMarker(lowerContent, []string{"project inventory", "inventoried", "workspace project", "projects in"})
	case "list_directory":
		return containsAnyMarker(lowerContent, []string{"listed", "directory", "folder contains", "files in"})
	case "glob_files":
		return containsAnyMarker(lowerContent, []string{"matched files", "glob", "files matching", "found files"})
	case "read_file":
		return containsAnyMarker(lowerContent, []string{"read_file", "read file", "file content"})
	case "ghola", "http_fetch", "web_search":
		return containsAnyMarker(lowerContent, []string{"fetched", "searched", "web", "page"})
	default:
		return false
	}
}

func hasRequestedActionEvidence(ctx *GuardContext) bool {
	requested := requestedActionClasses(ctx)
	if len(requested) == 0 {
		return false
	}
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsFailure(tr) {
			continue
		}
		for _, class := range requested {
			if toolResultMatchesRequestedAction(class, tr.ToolName) {
				return true
			}
		}
	}
	return false
}

func hasUntriedSelectedWebReadAlternates(ctx *GuardContext) bool {
	if ctx == nil || requestedActionClass(ctx) != agenttools.OperationWebRead {
		return false
	}
	selected := selectedWebReadToolSet(ctx.SelectedToolNames)
	if len(selected) < 2 {
		return false
	}
	attempted := map[string]struct{}{}
	for _, tr := range ctx.ToolResults {
		name := strings.ToLower(strings.TrimSpace(tr.ToolName))
		if _, ok := selected[name]; ok {
			attempted[name] = struct{}{}
		}
	}
	if len(attempted) == 0 || len(attempted) >= len(selected) {
		return false
	}
	return !hasSuccessfulSelectedWebReadResult(ctx, selected)
}

func hasSuccessfulSelectedWebReadResult(ctx *GuardContext, selected map[string]struct{}) bool {
	for _, tr := range ctx.ToolResults {
		name := strings.ToLower(strings.TrimSpace(tr.ToolName))
		if _, ok := selected[name]; !ok {
			continue
		}
		if !toolResultSignalsFailure(tr) {
			return true
		}
	}
	return false
}

func selectedWebReadToolSet(names []string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, raw := range names {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" || agenttools.OperationClassForName(name) != agenttools.OperationWebRead {
			continue
		}
		out[name] = struct{}{}
	}
	return out
}

func responseReportsWebReadFailure(content string) bool {
	lower := strings.ToLower(content)
	return containsAnyMarker(lower, []string{
		"captcha",
		"search failed",
		"search tool failed",
		"web search failed",
		"web search tool failed",
		"web search is unavailable",
		"couldn't pull",
		"could not pull",
		"couldn't retrieve",
		"could not retrieve",
		"couldn't fetch",
		"could not fetch",
		"without successful public web evidence",
		"without successful web evidence",
	})
}

func reportsFileExistenceCheckResult(ctx *GuardContext, content string) bool {
	if ctx == nil {
		return false
	}
	promptLower := strings.ToLower(ctx.UserPrompt)
	if !strings.Contains(promptLower, "check whether") || !strings.Contains(promptLower, "exists") {
		return false
	}
	contentLower := strings.ToLower(content)
	if !strings.Contains(contentLower, "exists") {
		return false
	}
	for _, path := range extractInspectionPathCandidates(ctx.UserPrompt) {
		trimmed := strings.TrimSpace(path)
		if trimmed != "" && strings.Contains(content, trimmed) {
			return true
		}
	}
	for _, token := range strings.Fields(ctx.UserPrompt) {
		candidate := strings.Trim(token, "`'\".,;:()[]{}")
		if strings.Contains(candidate, "/") && strings.Contains(content, candidate) {
			return true
		}
	}
	return false
}

func schedulingPromptAsksForObservedDetails(ctx *GuardContext) bool {
	if ctx == nil || requestedActionClass(ctx) != agenttools.OperationScheduling {
		return false
	}
	lower := strings.ToLower(ctx.UserPrompt)
	return containsAnyMarker(lower, []string{
		"what was scheduled",
		"exactly what",
		"tell me what",
		"show what",
		"confirm what",
	})
}

func schedulingResponseOmitsObservedCronDetails(ctx *GuardContext, content string) bool {
	if ctx == nil {
		return false
	}
	contentLower := strings.ToLower(content)
	for _, tr := range ctx.ToolResults {
		if !strings.EqualFold(strings.TrimSpace(tr.ToolName), "cron") || toolResultSignalsFailure(tr) {
			continue
		}
		outputLower := strings.ToLower(tr.Output)
		if !containsAnyMarker(outputLower, []string{"created cron job", "schedule="}) {
			continue
		}
		schedule := extractCronScheduleFromOutput(tr.Output)
		if schedule != "" && !strings.Contains(content, schedule) {
			return true
		}
		jobID := extractCronIDFromOutput(tr.Output)
		if jobID != "" && !strings.Contains(contentLower, strings.ToLower(jobID)) {
			return true
		}
	}
	return false
}

var cronScheduleMarkerRE = regexp.MustCompile(`schedule=([^,\)\s]+)`)
var cronIDMarkerRE = regexp.MustCompile(`\bid=([^,\)\s]+)`)

func extractCronScheduleFromOutput(output string) string {
	matches := cronScheduleMarkerRE.FindStringSubmatch(output)
	if len(matches) < 2 {
		return ""
	}
	return strings.TrimSpace(matches[1])
}

func extractCronIDFromOutput(output string) string {
	matches := cronIDMarkerRE.FindStringSubmatch(output)
	if len(matches) < 2 {
		return ""
	}
	return strings.TrimSpace(matches[1])
}

func toolResultMatchesRequestedAction(requested agenttools.OperationClass, toolName string) bool {
	actual := agenttools.OperationClassForName(toolName)
	if requested == agenttools.OperationUnknown {
		return !isGenericIntrospectionOperation(actual)
	}
	switch requested {
	case agenttools.OperationScheduling:
		return actual == agenttools.OperationScheduling
	case agenttools.OperationWebRead:
		return actual == agenttools.OperationWebRead ||
			(actual == agenttools.OperationExecution && selectedToolNameIsBrowserLike(toolName))
	case agenttools.OperationWorkspaceInspect:
		return actual == agenttools.OperationWorkspaceInspect ||
			actual == agenttools.OperationArtifactRead ||
			actual == agenttools.OperationInspection
	default:
		return actual == requested
	}
}

func isGenericIntrospectionOperation(op agenttools.OperationClass) bool {
	switch op {
	case agenttools.OperationRuntimeContextRead,
		agenttools.OperationCapabilityInventory,
		agenttools.OperationMemoryRead,
		agenttools.OperationTaskInspection:
		return true
	default:
		return false
	}
}

func hasConcreteActionBlock(ctx *GuardContext, content string) bool {
	lower := strings.ToLower(content)
	if !containsAnyMarker(lower, []string{
		"error", "failed", "denied", "blocked", "not allowed", "policy", "sandbox",
		"unavailable", "couldn't", "could not", "cannot", "can't",
	}) {
		return false
	}
	if reportsMissingRequiredToolSurface(ctx, lower) {
		return true
	}
	requested := requestedActionClass(ctx)
	for _, tr := range ctx.ToolResults {
		if !toolResultSignalsFailure(tr) {
			continue
		}
		if requested == agenttools.OperationUnknown || toolResultMatchesRequestedAction(requested, tr.ToolName) {
			return true
		}
	}
	return guardContextHasPolicyOrSandboxDenial(ctx)
}

func reportsMissingRequiredToolSurface(ctx *GuardContext, lower string) bool {
	if ctx == nil || hasEnforceableRequiredActionEvidence(ctx) {
		return false
	}
	for _, class := range requestedActionClasses(ctx) {
		switch class {
		case agenttools.OperationWebRead:
			if containsAnyMarker(lower, []string{
				"no web-read tool is selected",
				"no web read tool is selected",
				"no web-read tools are selected",
				"no web read tools are selected",
				"no web-read tool surface",
				"no web read tool surface",
			}) {
				return true
			}
		case agenttools.OperationArtifactWrite:
			if containsAnyMarker(lower, []string{
				"no artifact-write tool is selected",
				"no artifact write tool is selected",
				"no artifact-writing tool is selected",
				"no artifact writing tool is selected",
				"no write tool is selected",
				"no artifact-write tool surface",
			}) {
				return true
			}
		case agenttools.OperationWorkspaceInspect, agenttools.OperationInspection, agenttools.OperationArtifactRead:
			if containsAnyMarker(lower, []string{
				"no inspection tool is selected",
				"no workspace inspection tool is selected",
				"no file-read tool is selected",
				"no file read tool is selected",
				"no source-read tool is selected",
				"no source read tool is selected",
				"no inspection tool surface",
			}) {
				return true
			}
		case agenttools.OperationScheduling:
			if containsAnyMarker(lower, []string{
				"no scheduling tool is selected",
				"no cron tool is selected",
				"no scheduler tool is selected",
				"no scheduling tool surface",
			}) {
				return true
			}
		}
	}
	return false
}
