package pipeline

import (
	"os"
	"path/filepath"
	"strings"

	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/turntext"
)

type InspectionTargetResolution struct {
	ResolvedPaths         []string
	PromptSummary         string
	ClarificationRequired bool
}

type FilesystemDestinationResolution struct {
	ResolvedRoot          string
	PromptSummary         string
	UseConfiguredVault    bool
	ClarificationRequired bool
}

type SourceCodeTargetResolution struct {
	ResolvedRoot  string
	PromptSummary string
}

func referencesPriorInspectionRoot(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	return turntext.ContainsAnyMarker(lower, []string{"same", "still", "that", "current", "prior", "previous"}) &&
		turntext.ContainsAnyMarker(lower, []string{"tree", "folder", "directory", "path", "docs", "project", "repo", "repository"})
}

func ResolveInspectionTarget(content, workspace string, allowedPaths []string, cl classify.TurnClassification) InspectionTargetResolution {
	if !turntext.LooksLikeFocusedInspectionTurn(content, cl.LeansInspection()) {
		return InspectionTargetResolution{}
	}

	resolved := uniqueInspectionPaths(resolveExplicitInspectionPaths(content, workspace, allowedPaths))
	if len(resolved) == 0 {
		resolved = uniqueInspectionPaths(resolveAliasedInspectionPaths(content, workspace, allowedPaths))
	}

	switch len(resolved) {
	case 0:
		return InspectionTargetResolution{
			ClarificationRequired: true,
			PromptSummary:         turntext.InspectionShapingUnresolved(),
		}
	case 1:
		return InspectionTargetResolution{
			ResolvedPaths: resolved,
			PromptSummary: turntext.InspectionShapingResolved(resolved[0]),
		}
	default:
		return InspectionTargetResolution{
			ResolvedPaths:         resolved,
			ClarificationRequired: true,
			PromptSummary:         turntext.InspectionShapingCandidates(resolved),
		}
	}
}

func resolveExplicitInspectionPaths(content, workspace string, allowedPaths []string) []string {
	raw := turntext.ExtractInspectionPathCandidates(content)
	if len(raw) == 0 {
		return nil
	}
	var resolved []string
	for _, candidate := range raw {
		if path, ok := qualifyInspectionPath(candidate, workspace, allowedPaths); ok {
			resolved = append(resolved, path)
		}
	}
	return resolved
}

func resolveAliasedInspectionPaths(content, workspace string, allowedPaths []string) []string {
	lower := strings.ToLower(strings.TrimSpace(content))
	var resolved []string
	resolved = append(resolved, resolveVaultAliases(lower, workspace, allowedPaths)...)
	resolved = append(resolved, resolveWorkspaceAndCodeAliases(lower, workspace, allowedPaths)...)
	resolved = append(resolved, resolveHomeAliases(lower, workspace, allowedPaths)...)
	return resolved
}

func resolveVaultAliases(lower, workspace string, allowedPaths []string) []string {
	var resolved []string
	if strings.Contains(lower, "desktop") && strings.Contains(lower, "vault") {
		for _, path := range allowedPaths {
			pathLower := strings.ToLower(filepath.ToSlash(path))
			baseLower := strings.ToLower(filepath.Base(path))
			if strings.Contains(pathLower, "/desktop/") && strings.Contains(baseLower, "vault") {
				resolved = append(resolved, filepath.Clean(path))
			}
		}
	}
	if strings.Contains(lower, "workspace") && strings.Contains(lower, "vault") {
		workspaceVault := filepath.Clean(filepath.Join(workspace, "Vault"))
		if _, ok := qualifyInspectionPath(workspaceVault, workspace, allowedPaths); ok {
			resolved = append(resolved, workspaceVault)
		}
		for _, path := range allowedPaths {
			if strings.Contains(strings.ToLower(filepath.ToSlash(path)), "/workspace/vault") {
				resolved = append(resolved, filepath.Clean(path))
			}
		}
	}
	return resolved
}

func resolveWorkspaceAndCodeAliases(lower, workspace string, allowedPaths []string) []string {
	var resolved []string
	if workspace != "" && strings.Contains(lower, "workspace") &&
		turntext.ContainsAnyMarker(lower, []string{"projects", "files", "contents"}) {
		resolved = append(resolved, filepath.Clean(workspace))
	}
	if turntext.ContainsAnyMarker(lower, []string{"code folder", "code directory", "code repo", "code repos"}) {
		for _, path := range allowedPaths {
			pathLower := strings.ToLower(path)
			if strings.HasSuffix(pathLower, string(filepath.Separator)+"code") || strings.EqualFold(filepath.Base(path), "code") {
				resolved = append(resolved, filepath.Clean(path))
			}
		}
	}
	return resolved
}

func resolveHomeAliases(lower, workspace string, allowedPaths []string) []string {
	var resolved []string
	if turntext.ContainsAnyMarker(lower, []string{"home folder", "home directory", "my home"}) {
		if home := currentUserHomeDir(); home != "" {
			if path, ok := qualifyInspectionPath(home, workspace, allowedPaths); ok {
				resolved = append(resolved, path)
			}
		}
	}
	commonHomeAliases := map[string][]string{
		"Downloads": {"downloads", "download folder", "downloads folder"},
		"Desktop":   {"desktop", "desktop folder"},
		"Documents": {"documents", "documents folder"},
	}
	for dir, markers := range commonHomeAliases {
		if !turntext.ContainsAnyMarker(lower, markers) {
			continue
		}
		if path := resolveHomeChildAlias(dir, workspace, allowedPaths); path != "" {
			resolved = append(resolved, path)
		}
	}
	return resolved
}

func resolveHomeChildAlias(dir, workspace string, allowedPaths []string) string {
	home := currentUserHomeDir()
	if home == "" {
		return ""
	}
	candidate := filepath.Join(home, dir)
	if path, ok := qualifyInspectionPath(candidate, workspace, allowedPaths); ok {
		return path
	}
	for _, allowed := range allowedPaths {
		if strings.EqualFold(filepath.Base(allowed), dir) {
			return filepath.Clean(allowed)
		}
	}
	return ""
}

func qualifyInspectionPath(candidate, workspace string, allowedPaths []string) (string, bool) {
	clean := filepath.Clean(strings.TrimSpace(candidate))
	if strings.HasPrefix(clean, "~") {
		home := currentUserHomeDir()
		if home == "" {
			return "", false
		}
		if clean == "~" {
			clean = home
		} else {
			clean = filepath.Join(home, strings.TrimLeft(strings.TrimPrefix(clean, "~"), `/\`))
		}
	}
	if clean == "." || clean == "" || !filepath.IsAbs(clean) {
		return "", false
	}
	if workspace != "" && pathWithin(clean, workspace) {
		return clean, true
	}
	for _, allowed := range allowedPaths {
		if pathWithin(clean, allowed) {
			return clean, true
		}
	}
	return "", false
}

func currentUserHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Clean(home)
}

func pathWithin(path, root string) bool {
	path = filepath.Clean(path)
	root = filepath.Clean(root)
	if path == "" || root == "" {
		return false
	}
	if strings.EqualFold(path, root) {
		return true
	}
	rootLower := strings.ToLower(root)
	pathLower := strings.ToLower(path)
	return strings.HasPrefix(pathLower, rootLower+string(filepath.Separator))
}

func uniqueInspectionPaths(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		clean := filepath.Clean(path)
		key := strings.ToLower(clean)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, clean)
	}
	return out
}
