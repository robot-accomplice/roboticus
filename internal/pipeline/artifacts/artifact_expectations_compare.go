// Code organization: part of package artifacts, split from artifact_expectations.go (~500-line cap).
package artifacts

import (
	"regexp"
	"strings"

	"roboticus/internal/textutil"
)

var (
	inPlaceEditVerbPattern       = regexp.MustCompile(`(?i)\b(?:update|edit|modify|rewrite|patch|append\s+to|change|fix)\s+(?:(?:your|the|my|this|that)\s+)*(?:own\s+)?(?:file\s+)?(` + artifactPathPatternSource + `)\b`)
	inPlacePronounFollowPattern  = regexp.MustCompile(`(?i)^[\s,.;:-]*(?:first[\s,.;:-]*)?(?:and\s+|then\s+)(?:update|edit|modify|rewrite|patch|change|fix)\s+it\b`)
)

func classifySourceArtifactRefs(prompt string, expected []ExpectedArtifactSpec) []string {
	if strings.TrimSpace(prompt) == "" {
		return nil
	}
	expectedSet := make(map[string]struct{}, len(expected))
	expectedBaseSet := make(map[string]struct{}, len(expected))
	for _, spec := range expected {
		recordArtifactSupport(spec.Path, expectedSet, expectedBaseSet)
	}
	var refs []string
	seen := make(map[string]struct{})
	for _, idx := range sourceArtifactRefPattern.FindAllStringSubmatchIndex(prompt, -1) {
		if len(idx) < 4 {
			continue
		}
		path := strings.TrimSpace(prompt[idx[2]:idx[3]])
		key := normalizeArtifactPath(path)
		if key == "" {
			continue
		}
		base := ArtifactBaseName(key)
		if _, ok := expectedSet[key]; ok {
			continue
		}
		if base != "" {
			if _, ok := expectedBaseSet[base]; ok {
				continue
			}
		}
		if isInPlaceEditTarget(prompt, key, base, idx[1]) {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		refs = append(refs, path)
	}
	return refs
}

// isInPlaceEditTarget reports whether the prompt explicitly asks to modify the
// same file in place (e.g. "update OS.toml" or "Read /path/OS.toml first, then
// update it"), so it is not locked as a read-only SourceInput.
func isInPlaceEditTarget(prompt, normPath, base string, matchEnd int) bool {
	if matchEnd >= 0 && matchEnd < len(prompt) {
		tail := textutil.TruncateBytes(prompt[matchEnd:], 80)
		if inPlacePronounFollowPattern.MatchString(tail) {
			return true
		}
	}
	for _, m := range inPlaceEditVerbPattern.FindAllStringSubmatch(prompt, -1) {
		if len(m) < 2 {
			continue
		}
		editKey := normalizeArtifactPath(strings.TrimSpace(m[1]))
		if editKey == "" {
			continue
		}
		if editKey == normPath || (base != "" && ArtifactBaseName(editKey) == base) {
			return true
		}
	}
	return false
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

func parseInlineExpectedArtifactSpecs(prompt, baseDir string) []ExpectedArtifactSpec {
	matches := inlineExactArtifactPattern.FindAllStringSubmatchIndex(prompt, -1)
	if len(matches) == 0 {
		return nil
	}

	var specs []ExpectedArtifactSpec
	for i, match := range matches {
		pathBaseDir := baseDir
		if len(match) >= 6 && match[4] >= 0 && match[5] >= 0 {
			pathBaseDir = artifactContextBaseDir(prompt[match[4]:match[5]], baseDir)
		}
		path := resolveExpectedArtifactPath(prompt[match[2]:match[3]], pathBaseDir)
		contentStart := match[1]
		contentEnd := len(prompt)
		if i+1 < len(matches) {
			contentEnd = matches[i+1][0]
		}
		content := trimExpectedArtifactContent(prompt[contentStart:contentEnd])
		if content == "" {
			continue
		}
		specs = append(specs, ExpectedArtifactSpec{
			ArtifactKind: classifyArtifactKind(prompt, path),
			Path:         path,
			ExactContent: content,
		})
	}
	return specs
}
