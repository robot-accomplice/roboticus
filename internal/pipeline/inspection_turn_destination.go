// Code organization: part of package pipeline, split from inspection_turn.go (~500-line cap).
package pipeline

import (
	"fmt"
	"kopos/internal/pipeline/classify"
	"path/filepath"
	"strings"
)

func ResolveFilesystemDestination(content, workspace string, allowedPaths []string, configuredVault string) FilesystemDestinationResolution {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return FilesystemDestinationResolution{}
	}
	if !looksLikeFilesystemAuthoringTurn(lower) {
		return FilesystemDestinationResolution{}
	}

	if strings.Contains(lower, "workspace") && strings.Contains(lower, "vault") {
		root := filepath.Clean(configuredVault)
		if root == "." || root == "" {
			root = filepath.Join(workspace, "Vault")
		}
		if path, ok := qualifyDestinationPath(root, workspace, allowedPaths, configuredVault); ok {
			return FilesystemDestinationResolution{
				ResolvedRoot:       path,
				UseConfiguredVault: samePath(path, configuredVault),
				PromptSummary:      buildDestinationSummary(path, samePath(path, configuredVault)),
			}
		}
	}

	for _, candidate := range extractInspectionPathCandidates(content) {
		if path, ok := qualifyDestinationPath(candidate, workspace, allowedPaths, configuredVault); ok {
			return FilesystemDestinationResolution{
				ResolvedRoot:       path,
				UseConfiguredVault: samePath(path, configuredVault),
				PromptSummary:      buildDestinationSummary(path, samePath(path, configuredVault)),
			}
		}
	}

	if strings.Contains(lower, "desktop") && strings.Contains(lower, "vault") {
		for _, path := range allowedPaths {
			pathLower := strings.ToLower(filepath.ToSlash(path))
			baseLower := strings.ToLower(filepath.Base(path))
			if strings.Contains(pathLower, "/desktop/") && strings.Contains(baseLower, "vault") {
				clean := filepath.Clean(path)
				return FilesystemDestinationResolution{
					ResolvedRoot:       clean,
					UseConfiguredVault: samePath(clean, configuredVault),
					PromptSummary:      buildDestinationSummary(clean, samePath(clean, configuredVault)),
				}
			}
		}
		return FilesystemDestinationResolution{
			ClarificationRequired: true,
			PromptSummary:         "This turn requests authoring into a Desktop vault, but the destination root is still ambiguous. Ask one precise clarifying question requesting the exact destination path before writing.",
		}
	}

	if strings.Contains(lower, "vault") && strings.TrimSpace(configuredVault) != "" {
		root := filepath.Clean(configuredVault)
		if path, ok := qualifyDestinationPath(root, workspace, allowedPaths, configuredVault); ok {
			return FilesystemDestinationResolution{
				ResolvedRoot:       path,
				UseConfiguredVault: true,
				PromptSummary:      buildDestinationSummary(path, true),
			}
		}
	}

	return FilesystemDestinationResolution{}
}

func qualifyDestinationPath(candidate, workspace string, allowedPaths []string, configuredVault string) (string, bool) {
	if strings.TrimSpace(configuredVault) != "" && samePath(candidate, configuredVault) {
		return filepath.Clean(configuredVault), true
	}
	return qualifyInspectionPath(candidate, workspace, allowedPaths)
}

func looksLikeFilesystemAuthoringTurn(lower string) bool {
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
	return containsAnyMarker(lower, actionMarkers) && containsAnyMarker(lower, targetMarkers)
}

func looksLikeInspectionBackedArtifactAuthoring(content string, cl classify.TurnClassification) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" || !looksLikeFilesystemAuthoringTurn(lower) {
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
	targetBacked := looksLikeFocusedInspectionTurn(content, cl.LeansInspection()) ||
		containsAnyMarker(lower, []string{"code folder", "code directory", "workspace", "desktop vault", "desktop"}) ||
		len(extractInspectionPathCandidates(content)) > 0
	return targetBacked && containsAnyMarker(lower, reportMarkers) && containsAnyMarker(lower, sourceMarkers)
}

func looksLikeSourceBackedCodeTask(content string) bool {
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
	return containsAnyMarker(lower, actionMarkers) && containsAnyMarker(lower, targetMarkers)
}

func ResolveSourceCodeTarget(content, currentRoot string, allowedPaths []string) SourceCodeTargetResolution {
	if !looksLikeSourceBackedCodeTask(content) {
		return SourceCodeTargetResolution{}
	}
	if currentRoot == "" {
		return SourceCodeTargetResolution{}
	}
	if _, ok := qualifyInspectionPath(currentRoot, "", allowedPaths); !ok {
		return SourceCodeTargetResolution{}
	}
	root := filepath.Clean(currentRoot)
	return SourceCodeTargetResolution{
		ResolvedRoot:  root,
		PromptSummary: fmt.Sprintf("This turn requests source-backed code work in the current repository root %s. Start there. Use list_directory, glob_files, and read_file to locate authoritative source files before proposing or applying a refactor. Prefer the current repository over broad parent-directory inventory unless direct inspection of this root proves insufficient.", root),
	}
}

func buildDestinationSummary(root string, configuredVault bool) string {
	if configuredVault {
		return fmt.Sprintf("This turn requests authoring into the configured Obsidian vault at %s. Use obsidian_write for vault-relative notes, or write_file with an absolute path under this root when the operator requests a specific absolute destination.", root)
	}
	return fmt.Sprintf("This turn requests authoring into the allowlisted destination root %s. This path is writable. If writing a Markdown note with obsidian_write, pass this root as vault_path; otherwise use write_file or edit_file with an absolute path under this root. If the operator asked for a new document without naming a file, choose a concise descriptive markdown filename under this root instead of claiming incapacity.", root)
}

func samePath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}
