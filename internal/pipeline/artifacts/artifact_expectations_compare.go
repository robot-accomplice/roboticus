// Code organization: part of package artifacts, split from artifact_expectations.go (~500-line cap).
package artifacts

import (
	"strings"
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
	for _, match := range sourceArtifactRefPattern.FindAllStringSubmatch(prompt, -1) {
		if len(match) < 2 {
			continue
		}
		path := strings.TrimSpace(match[1])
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
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		refs = append(refs, path)
	}
	return refs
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
