// Code organization: part of package pipeline, split from artifact_expectations.go (~500-line cap).
package artifacts

import (
	"kopos/internal/pipeline/turntext"
	"path/filepath"
	"strings"
)

func artifactContextBaseDir(context, fallback string) string {
	for _, candidate := range turntext.ExtractInspectionPathCandidates(context) {
		candidate = strings.TrimSpace(candidate)
		if candidate != "" && filepath.IsAbs(candidate) {
			return candidate
		}
	}
	return fallback
}

func parseOrdinalExpectedArtifactSpecs(prompt, baseDir string) []ExpectedArtifactSpec {
	targets := orderedArtifactTargets(prompt)
	if len(targets) == 0 {
		return nil
	}

	type ordinalMarker struct {
		Path  string
		Start int
		End   int
	}

	var markers []ordinalMarker
	for i, pattern := range ordinalExactContentPatterns {
		if i >= len(targets) {
			break
		}
		loc := pattern.FindStringIndex(prompt)
		if loc == nil {
			break
		}
		markers = append(markers, ordinalMarker{
			Path:  resolveExpectedArtifactPath(targets[i].Path, baseDir),
			Start: loc[0],
			End:   loc[1],
		})
	}
	if len(markers) == 0 {
		return nil
	}

	var specs []ExpectedArtifactSpec
	for i, marker := range markers {
		end := len(prompt)
		if i+1 < len(markers) {
			end = markers[i+1].Start
		}
		content := trimExpectedArtifactContent(prompt[marker.End:end])
		if content == "" {
			continue
		}
		specs = append(specs, ExpectedArtifactSpec{
			ArtifactKind: classifyArtifactKind(prompt, marker.Path),
			Path:         marker.Path,
			ExactContent: content,
		})
	}
	return specs
}

func orderedArtifactTargets(prompt string) []artifactTargetMatch {
	matches := artifactTargetPattern.FindAllStringIndex(prompt, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	var targets []artifactTargetMatch
	for _, idx := range matches {
		path := prompt[idx[0]:idx[1]]
		key := normalizeArtifactPath(path)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		targets = append(targets, artifactTargetMatch{
			Path:  path,
			Start: idx[0],
			End:   idx[1],
		})
	}
	return targets
}

func extractClaimedArtifactPaths(content string) []string {
	matches := artifactTargetPattern.FindAllStringIndex(content, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	var claims []string
	for _, idx := range matches {
		path := strings.TrimSpace(content[idx[0]:idx[1]])
		key := normalizeArtifactPath(path)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		claims = append(claims, path)
	}
	return claims
}

func classifyArtifactKind(prompt, path string) string {
	lower := strings.ToLower(prompt)
	if strings.Contains(lower, "obsidian") || strings.Contains(lower, "vault") {
		return "obsidian_note"
	}
	return "workspace_file"
}

func explicitArtifactContainerDir(prompt string) string {
	match := artifactContainerDirPattern.FindStringSubmatch(prompt)
	if len(match) < 2 {
		return ""
	}
	dir := strings.TrimSpace(match[1])
	dir = strings.Trim(dir, "`'\".,:;)")
	if isRootedArtifactPath(dir) {
		return strings.TrimRight(dir, `/\`)
	}
	return strings.Trim(dir, `/\`)
}

func resolveExpectedArtifactPath(path, baseDir string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" || baseDir == "" || containsPathSeparator(trimmed) || isRootedArtifactPath(trimmed) {
		return trimmed
	}
	if filepath.IsAbs(baseDir) {
		return filepath.Join(filepath.Clean(baseDir), trimmed)
	}
	if isRootedArtifactPath(baseDir) {
		return strings.TrimRight(baseDir, `/\`) + string(preferredArtifactSeparator(baseDir)) + trimmed
	}
	return strings.Trim(baseDir, "/") + "/" + trimmed
}

func trimExpectedArtifactContent(content string) string {
	trimmed := strings.TrimSpace(content)
	if loc := postArtifactDirectivePattern.FindStringIndex(trimmed); loc != nil {
		trimmed = strings.TrimSpace(trimmed[:loc[0]])
	}
	lower := strings.ToLower(trimmed)
	for _, marker := range []string{
		". if you cannot verify",
		". if you can't verify",
		". verify the write",
		". do not claim",
		". don't claim",
		". when done",
		". after writing",
	} {
		if idx := strings.Index(lower, marker); idx >= 0 {
			trimmed = strings.TrimSpace(trimmed[:idx])
			lower = strings.ToLower(trimmed)
		}
	}
	trimmed = trailingArtifactBulletPattern.ReplaceAllString(trimmed, "")
	trimmed = intraArtifactConnectorPattern.ReplaceAllString(trimmed, "")
	return strings.TrimSpace(trimmed)
}

func normalizeArtifactPath(path string) string {
	trimmed := strings.TrimSpace(path)
	trimmed = strings.ReplaceAll(trimmed, `\`, `/`)
	return strings.ToLower(trimmed)
}

func normalizeArtifactPathForExactMatch(path string) string {
	trimmed := strings.TrimSpace(path)
	if filepath.IsAbs(trimmed) {
		trimmed = filepath.Clean(trimmed)
	}
	return normalizeArtifactPath(trimmed)
}

func ArtifactBaseName(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.ReplaceAll(trimmed, `\`, `/`)
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 && idx+1 < len(trimmed) {
		return trimmed[idx+1:]
	}
	return trimmed
}

func containsPathSeparator(path string) bool {
	return strings.Contains(path, "/") || strings.Contains(path, `\`)
}

func isRootedArtifactPath(path string) bool {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return false
	}
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) {
		return true
	}
	if len(trimmed) >= 3 && trimmed[1] == ':' && (trimmed[2] == '\\' || trimmed[2] == '/') {
		return true
	}
	return false
}

func preferredArtifactSeparator(path string) rune {
	if strings.Contains(path, `\`) && !strings.Contains(path, "/") {
		return '\\'
	}
	return '/'
}

func recordArtifactSupport(path string, supported, supportedBase map[string]struct{}) {
	key := normalizeArtifactPath(path)
	if key == "" {
		return
	}
	supported[key] = struct{}{}
	base := ArtifactBaseName(key)
	if base != "" {
		supportedBase[base] = struct{}{}
	}
}

func normalizeArtifactContent(content string) string {
	return strings.ReplaceAll(strings.TrimSpace(content), "\r\n", "\n")
}
