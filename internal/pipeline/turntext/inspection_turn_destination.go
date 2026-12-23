package turntext

import (
	"kopos/internal/pipeline/classify"
	"regexp"
	"strings"
)

var (
	inlineURLStripPattern   = regexp.MustCompile(`https?://\S+`)
	namedArtifactFileTarget = regexp.MustCompile(`(?:^|[\s"'` + "`" + `(])(?:\.{1,2}/)?(?:[a-z0-9_][a-z0-9_.-]*/)*[a-z0-9_][a-z0-9_.-]*\.([a-z][a-z0-9]{0,10})(?:$|[\s"'` + "`" + `.,:;!?)\]}])`)
)

// hasNamedArtifactPath reports whether lower names a filesystem path target
// (any extension, relative or absolute), ignoring URLs so web requests are not
// misclassified as local file writes (#293).
func hasNamedArtifactPath(lower string) bool {
	stripped := inlineURLStripPattern.ReplaceAllString(lower, " ")
	if len(ExtractInspectionPathCandidates(stripped)) > 0 {
		return true
	}
	for _, m := range namedArtifactFileTarget.FindAllStringSubmatch(stripped, -1) {
		if len(m) < 2 {
			continue
		}
		// Skip bare domain names like "example.com" when there is no path separator.
		if !strings.Contains(m[0], "/") && isCommonDomainTLD(m[1]) {
			continue
		}
		return true
	}
	return false
}

func isCommonDomainTLD(ext string) bool {
	switch ext {
	case "com", "org", "net", "io", "ai", "dev", "gov", "edu":
		return true
	default:
		return false
	}
}

func LooksLikeFilesystemAuthoringTurn(lower string) bool {
	if lower == "" {
		return false
	}
	actionMarkers := []string{
		"write", "create", "generate", "save", "draft",
		"capture", "capturing",
	}
	if !ContainsAnyMarker(lower, actionMarkers) {
		return false
	}
	targetMarkers := []string{
		"document", "report", "note", "file", "markdown",
		"vault", "folder", "directory",
	}
	return ContainsAnyMarker(lower, targetMarkers) || hasNamedArtifactPath(lower)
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
