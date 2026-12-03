package turntext

import (
	"kopos/internal/pipeline/classify"
	"strings"
)

func LooksLikeFilesystemAuthoringTurn(lower string) bool {
	if lower == "" {
		return false
	}
	actionMarkers := []string{
		"write", "create", "generate", "save", "draft",
		"capture", "capturing",
	}
	targetMarkers := []string{
		"document", "report", "note", "file", "markdown",
		"vault", "folder", "directory",
	}
	return ContainsAnyMarker(lower, actionMarkers) && ContainsAnyMarker(lower, targetMarkers)
}

func LooksLikeInspectionBackedArtifactAuthoring(content string, cl classify.TurnClassification) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" || !LooksLikeFilesystemAuthoringTurn(lower) {
		return false
	}

	reportMarkers := []string{
		"report", "inventory", "summary", "table", "fields",
		"ordered by", "sorted by", "order them",
	}
	sourceMarkers := []string{
		"project", "projects", "repo", "repos", "repository", "repositories",
		"code folder", "code directory", "workspace", "vault", "folder", "directory",
		"remote origin", "origin repo", "git",
	}
	targetBacked := LooksLikeFocusedInspectionTurn(content, cl.LeansInspection()) ||
		ContainsAnyMarker(lower, []string{"code folder", "code directory", "workspace", "desktop vault", "desktop"}) ||
		len(ExtractInspectionPathCandidates(content)) > 0
	return targetBacked && ContainsAnyMarker(lower, reportMarkers) && ContainsAnyMarker(lower, sourceMarkers)
}

func LooksLikeSourceBackedCodeTask(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	actionMarkers := []string{
		"refactor", "fix", "debug", "modify", "update", "extend",
		"rewrite", "migrate", "optimize", "support hot-reload",
		"add support", "rollback on failure", "emit structured change events",
	}
	targetMarkers := []string{
		"parser", "implementation", "codebase", "repository", "repo",
		"module", "function", "service", "handler", "pipeline",
		"config", "configuration", "current repository", "current codebase",
	}
	return ContainsAnyMarker(lower, actionMarkers) && ContainsAnyMarker(lower, targetMarkers)
}
